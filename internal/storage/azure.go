package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/sirupsen/logrus"
	"cachetf/internal/metrics"
)

// AzureStorage implements Storage interface for Azure Blob Storage
type AzureStorage struct {
	client    *azblob.Client
	container string
	logger    *logrus.Logger
	metrics   *metrics.CacheMetrics
}

// AzureConfig holds the configuration for Azure storage
type AzureConfig struct {
	AccountName   string
	Container     string
	ConnectionString string // Optional: use connection string instead of default credentials
}

// NewAzureStorage creates a new Azure storage instance
func NewAzureStorage(cfg *AzureConfig, logger *logrus.Logger) (*AzureStorage, error) {
	if cfg == nil {
		return nil, errors.New("Azure config cannot be nil")
	}

	var client *azblob.Client
	var err error

	if cfg.ConnectionString != "" {
		// Use connection string if provided
		client, err = azblob.NewClientFromConnectionString(cfg.ConnectionString, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create Azure client from connection string: %w", err)
		}
	} else {
		// Use default Azure credentials (managed identity, environment variables, etc.)
		credential, err := azidentity.NewDefaultAzureCredential(nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create Azure credential: %w", err)
		}

		serviceURL := fmt.Sprintf("https://%s.blob.core.windows.net/", cfg.AccountName)
		client, err = azblob.NewClient(serviceURL, credential, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create Azure client: %w", err)
		}
	}

	return &AzureStorage{
		client:    client,
		container: cfg.Container,
		logger:    logger,
		metrics:   metrics.NewCacheMetrics(),
	}, nil
}

// Get downloads a file from Azure Blob Storage
func (a *AzureStorage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	// Check if file exists first
	exists, err := a.Exists(ctx, key)
	if err != nil {
		return nil, err
	}

	if !exists {
		a.metrics.RecordMiss()
		a.logger.WithField("key", key).Debug("Cache miss: file not found in Azure Blob Storage")
		return nil, os.ErrNotExist
	}

	// File exists, get it
	response, err := a.client.DownloadStream(ctx, a.container, key, nil)
	if err != nil {
		a.logger.WithError(err).WithField("key", key).Error("Failed to get object from Azure Blob Storage")
		return nil, fmt.Errorf("failed to get object %s: %v", key, err)
	}

	// Record the hit and update metrics
	a.metrics.RecordHit()
	if response.ContentLength != nil && *response.ContentLength > 0 {
		a.metrics.UpdateSize(*response.ContentLength)
	}

	a.logger.WithField("key", key).Debug("Cache hit: file found in Azure Blob Storage")
	return response.Body, nil
}

// Put uploads a file to Azure Blob Storage
func (a *AzureStorage) Put(ctx context.Context, key string, data io.Reader) error {
	// Check if file already exists to update size metrics
	exists, err := a.Exists(ctx, key)
	if err != nil {
		a.logger.WithError(err).WithField("key", key).Error("Failed to check if object exists")
		return fmt.Errorf("failed to check if object exists: %w", err)
	}

	var oldSize int64
	if exists {
		// Get the current size to update metrics - using HeadBlob which is available
		blobClient := a.client.ServiceClient().NewContainerClient(a.container).NewBlobClient(key)
		props, err := blobClient.GetProperties(ctx, nil)
		if err == nil && props.ContentLength != nil {
			oldSize = *props.ContentLength
			a.metrics.UpdateSize(-oldSize)
		}
	}

	// Upload the file
	_, err = a.client.UploadStream(ctx, a.container, key, data, nil)
	if err != nil {
		a.metrics.RecordError("put")
		return fmt.Errorf("failed to upload object %s: %v", key, err)
	}

	// Update metrics with new size
	blobClient := a.client.ServiceClient().NewContainerClient(a.container).NewBlobClient(key)
	props, err := blobClient.GetProperties(ctx, nil)
	if err == nil && props.ContentLength != nil {
		a.metrics.UpdateSize(*props.ContentLength)
	}

	a.logger.WithField("path", key).Info("Successfully uploaded object to Azure Blob Storage")
	return nil
}

// Exists checks if a file exists in Azure Blob Storage
func (a *AzureStorage) Exists(ctx context.Context, key string) (bool, error) {
	blobClient := a.client.ServiceClient().NewContainerClient(a.container).NewBlobClient(key)
	_, err := blobClient.GetProperties(ctx, nil)

	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			return false, nil
		}
		a.metrics.RecordError("exists")
		return false, fmt.Errorf("failed to check if object exists: %w", err)
	}

	return true, nil
}

// DeleteByPrefix deletes all objects with the given prefix
func (a *AzureStorage) DeleteByPrefix(ctx context.Context, prefix string) (int, error) {
	a.logger.WithField("prefix", prefix).Info("Deleting objects by prefix")

	listOptions := &azblob.ListBlobsFlatOptions{
		Prefix: &prefix,
	}

	pager := a.client.NewListBlobsFlatPager(a.container, listOptions)

	var totalSize int64
	var deletedCount int
	var blobsToDelete []string

	// First, collect all blobs and their sizes
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			a.metrics.RecordError("delete_by_prefix")
			return deletedCount, fmt.Errorf("failed to list blobs: %w", err)
		}

		for _, blob := range page.Segment.BlobItems {
			if blob.Name != nil {
				blobsToDelete = append(blobsToDelete, *blob.Name)
				if blob.Properties != nil && blob.Properties.ContentLength != nil {
					totalSize += *blob.Properties.ContentLength
				}
			}
		}
	}

	// If no blobs found, return early
	if len(blobsToDelete) == 0 {
		a.logger.WithField("prefix", prefix).Info("No objects found with prefix")
		return 0, nil
	}

	// Delete blobs one by one (Azure doesn't have batch delete like S3)
	for _, blobName := range blobsToDelete {
		_, err := a.client.DeleteBlob(ctx, a.container, blobName, nil)
		if err != nil {
			a.metrics.RecordError("delete_by_prefix")
			a.logger.WithError(err).WithField("blob", blobName).Error("Failed to delete blob")
			continue
		}
		deletedCount++
	}

	// Update metrics
	if totalSize > 0 {
		a.metrics.UpdateSize(-totalSize)
	}
	a.metrics.RecordDeletion(deletedCount)

	a.logger.WithFields(logrus.Fields{
		"prefix": prefix,
		"count":  deletedCount,
		"size":   totalSize,
	}).Info("Finished deleting objects by prefix")

	return deletedCount, nil
}

