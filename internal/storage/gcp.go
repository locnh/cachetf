package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"cloud.google.com/go/storage"
	"github.com/sirupsen/logrus"
	"google.golang.org/api/iterator"
	"cachetf/internal/metrics"
)

// GCPStorage implements Storage interface for Google Cloud Storage
type GCPStorage struct {
	client  *storage.Client
	bucket  string
	logger  *logrus.Logger
	metrics *metrics.CacheMetrics
}

// GCPConfig holds the configuration for GCP storage
type GCPConfig struct {
	Bucket    string
	ProjectID string
}

// NewGCPStorage creates a new GCP storage instance
func NewGCPStorage(cfg *GCPConfig, logger *logrus.Logger) (*GCPStorage, error) {
	if cfg == nil {
		return nil, errors.New("GCP config cannot be nil")
	}

	ctx := context.Background()
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCP storage client: %w", err)
	}

	return &GCPStorage{
		client:  client,
		bucket:  cfg.Bucket,
		logger:  logger,
		metrics: metrics.NewCacheMetrics(),
	}, nil
}

// Get downloads a file from GCS
func (g *GCPStorage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	// Check if file exists first
	exists, err := g.Exists(ctx, key)
	if err != nil {
		return nil, err
	}

	if !exists {
		g.metrics.RecordMiss()
		g.logger.WithField("key", key).Debug("Cache miss: file not found in GCS")
		return nil, os.ErrNotExist
	}

	// File exists, get it
	obj := g.client.Bucket(g.bucket).Object(key)
	reader, err := obj.NewReader(ctx)
	if err != nil {
		g.logger.WithError(err).WithField("key", key).Error("Failed to get object from GCS")
		return nil, fmt.Errorf("failed to get object %s: %v", key, err)
	}

	// Record the hit and update metrics
	g.metrics.RecordHit()
	if reader.Attrs.Size > 0 {
		g.metrics.UpdateSize(reader.Attrs.Size)
	}

	g.logger.WithField("key", key).Debug("Cache hit: file found in GCS")
	return reader, nil
}

// Put uploads a file to GCS
func (g *GCPStorage) Put(ctx context.Context, key string, data io.Reader) error {
	// Check if file already exists to update size metrics
	exists, err := g.Exists(ctx, key)
	if err != nil {
		g.logger.WithError(err).WithField("key", key).Error("Failed to check if object exists")
		return fmt.Errorf("failed to check if object exists: %w", err)
	}

	var oldSize int64
	if exists {
		// Get the current size to update metrics
		obj := g.client.Bucket(g.bucket).Object(key)
		attrs, err := obj.Attrs(ctx)
		if err == nil {
			oldSize = attrs.Size
			g.metrics.UpdateSize(-oldSize)
		}
	}

	// Upload the file
	obj := g.client.Bucket(g.bucket).Object(key)
	writer := obj.NewWriter(ctx)

	_, err = io.Copy(writer, data)
	if err != nil {
		writer.Close()
		g.metrics.RecordError("put")
		return fmt.Errorf("failed to upload object %s: %v", key, err)
	}

	if err := writer.Close(); err != nil {
		g.metrics.RecordError("put")
		return fmt.Errorf("failed to close writer for object %s: %v", key, err)
	}

	// Update metrics with new size
	attrs, err := obj.Attrs(ctx)
	if err == nil {
		g.metrics.UpdateSize(attrs.Size)
	}

	g.logger.WithField("path", key).Info("Successfully uploaded object to GCS")
	return nil
}

// Exists checks if a file exists in GCS
func (g *GCPStorage) Exists(ctx context.Context, key string) (bool, error) {
	obj := g.client.Bucket(g.bucket).Object(key)
	_, err := obj.Attrs(ctx)

	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return false, nil
		}
		g.metrics.RecordError("exists")
		return false, fmt.Errorf("failed to check if object exists: %w", err)
	}

	return true, nil
}

// DeleteByPrefix deletes all objects with the given prefix
func (g *GCPStorage) DeleteByPrefix(ctx context.Context, prefix string) (int, error) {
	g.logger.WithField("prefix", prefix).Info("Deleting objects by prefix")

	bucket := g.client.Bucket(g.bucket)
	query := &storage.Query{Prefix: prefix}
	it := bucket.Objects(ctx, query)

	var totalSize int64
	var deletedCount int
	var objectsToDelete []string

	// First, collect all objects and their sizes
	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			g.metrics.RecordError("delete_by_prefix")
			return deletedCount, fmt.Errorf("failed to list objects: %w", err)
		}

		objectsToDelete = append(objectsToDelete, attrs.Name)
		totalSize += attrs.Size
	}

	// If no objects found, return early
	if len(objectsToDelete) == 0 {
		g.logger.WithField("prefix", prefix).Info("No objects found with prefix")
		return 0, nil
	}

	// Delete objects one by one (GCS doesn't have batch delete like S3)
	for _, objName := range objectsToDelete {
		obj := bucket.Object(objName)
		if err := obj.Delete(ctx); err != nil {
			g.metrics.RecordError("delete_by_prefix")
			g.logger.WithError(err).WithField("object", objName).Error("Failed to delete object")
			continue
		}
		deletedCount++
	}

	// Update metrics
	if totalSize > 0 {
		g.metrics.UpdateSize(-totalSize)
	}
	g.metrics.RecordDeletion(deletedCount)

	g.logger.WithFields(logrus.Fields{
		"prefix": prefix,
		"count":  deletedCount,
		"size":   totalSize,
	}).Info("Finished deleting objects by prefix")

	return deletedCount, nil
}

