package config

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

// StorageType defines the type of storage to use
type StorageType string

const (
	StorageTypeLocal StorageType = "local"
	StorageTypeS3    StorageType = "s3"
	StorageTypeGCP   StorageType = "gcp"
	StorageTypeAzure StorageType = "azure"
)

// S3Config holds S3 storage configuration
type S3Config struct {
	Bucket string `env:"S3_BUCKET"`
	Region string `env:"S3_REGION" envDefault:"eu-central-1"`
}

// GCPConfig holds GCP storage configuration
type GCPConfig struct {
	Bucket    string `env:"GCP_BUCKET"`
	ProjectID string `env:"GCP_PROJECT_ID"`
}

// AzureConfig holds Azure storage configuration
type AzureConfig struct {
	AccountName      string `env:"AZURE_ACCOUNT_NAME"`
	Container        string `env:"AZURE_CONTAINER"`
	ConnectionString string `env:"AZURE_CONNECTION_STRING"`
}

// Validate checks if the S3 configuration is valid
func (c *S3Config) Validate() error {
	if c.Bucket == "" {
		return fmt.Errorf("S3_BUCKET is required when using S3 storage")
	}
	if c.Region == "" {
		return fmt.Errorf("S3_REGION is required when using S3 storage")
	}
	return nil
}

// Validate checks if the GCP configuration is valid
func (c *GCPConfig) Validate() error {
	if c.Bucket == "" {
		return fmt.Errorf("GCP_BUCKET is required when using GCP storage")
	}
	return nil
}

// Validate checks if the Azure configuration is valid
func (c *AzureConfig) Validate() error {
	if c.Container == "" {
		return fmt.Errorf("AZURE_CONTAINER is required when using Azure storage")
	}
	if c.AccountName == "" && c.ConnectionString == "" {
		return fmt.Errorf("either AZURE_ACCOUNT_NAME or AZURE_CONNECTION_STRING is required when using Azure storage")
	}
	return nil
}

// CacheConfig holds cache-related configuration
type CacheConfig struct {
	CacheVersionLists bool          `env:"CACHE_VERSION_LISTS" envDefault:"true"`
	VersionListTTL    time.Duration `env:"VERSION_LIST_TTL" envDefault:"1h"`
}

// Config holds the application configuration
type Config struct {
	ServerPort  int         `env:"PORT" envDefault:"8080"`
	MetricsPort int         `env:"METRICS_PORT" envDefault:"9100"`
	URIPrefix   string      `env:"URI_PREFIX" envDefault:"/providers"`
	StorageType StorageType `env:"STORAGE_TYPE" envDefault:"local"`
	CacheDir    string      `env:"CACHE_DIR" envDefault:"./cache"`
	LogLevel    string      `env:"LOG_LEVEL" envDefault:"info"`
	Cache       CacheConfig
	S3          S3Config
	GCP         GCPConfig
	Azure       AzureConfig
}

// Validate checks if the configuration is valid
func (c *Config) Validate() error {
	if c.ServerPort <= 0 || c.ServerPort > 65535 {
		return fmt.Errorf("invalid PORT: must be between 1 and 65535")
	}

	switch c.StorageType {
	case StorageTypeS3:
		if err := c.S3.Validate(); err != nil {
			return fmt.Errorf("invalid S3 configuration: %w", err)
		}
	case StorageTypeGCP:
		if err := c.GCP.Validate(); err != nil {
			return fmt.Errorf("invalid GCP configuration: %w", err)
		}
	case StorageTypeAzure:
		if err := c.Azure.Validate(); err != nil {
			return fmt.Errorf("invalid Azure configuration: %w", err)
		}
	case StorageTypeLocal:
		// Local storage doesn't need validation
	default:
		return fmt.Errorf("invalid STORAGE_TYPE: must be 'local', 's3', 'gcp', or 'azure'")
	}

	return nil
}

// IsS3 returns true if the storage type is S3
func (c *Config) IsS3() bool {
	return c.StorageType == StorageTypeS3
}

// IsGCP returns true if the storage type is GCP
func (c *Config) IsGCP() bool {
	return c.StorageType == StorageTypeGCP
}

// IsAzure returns true if the storage type is Azure
func (c *Config) IsAzure() bool {
	return c.StorageType == StorageTypeAzure
}

// IsLocal returns true if the storage type is local filesystem
func (c *Config) IsLocal() bool {
	return c.StorageType == StorageTypeLocal
}

// LoadConfig loads configuration from environment variables
func LoadConfig() (*Config, error) {
	// Load .env file if it exists (ignoring errors as .env is optional)
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("error loading .env file: %w", err)
	}

	// Load basic configuration
	port, err := strconv.Atoi(getEnv("PORT", "8080"))
	if err != nil {
		return nil, fmt.Errorf("invalid PORT value: %w", err)
	}

	metricsPort, err := strconv.Atoi(getEnv("METRICS_PORT", "9100"))
	if err != nil {
		return nil, fmt.Errorf("invalid METRICS_PORT value: %w", err)
	}

	storageType := StorageType(getEnv("STORAGE_TYPE", "local"))
	if storageType != StorageTypeLocal && storageType != StorageTypeS3 && storageType != StorageTypeGCP && storageType != StorageTypeAzure {
		return nil, fmt.Errorf("invalid STORAGE_TYPE: must be 'local', 's3', 'gcp', or 'azure'")
	}

	// Parse cache configuration
	cacheVersionLists := getEnv("CACHE_VERSION_LISTS", "true") == "true"
	
	versionListTTL, err := time.ParseDuration(getEnv("VERSION_LIST_TTL", "1h"))
	if err != nil {
		return nil, fmt.Errorf("invalid VERSION_LIST_TTL value: %w", err)
	}

	// Create config instance
	cfg := &Config{
		ServerPort:  port,
		MetricsPort: metricsPort,
		URIPrefix:   getEnv("URI_PREFIX", "/providers"),
		StorageType: storageType,
		CacheDir:    getEnv("CACHE_DIR", "./cache"),
		LogLevel:    getEnv("LOG_LEVEL", "info"),
		Cache: CacheConfig{
			CacheVersionLists: cacheVersionLists,
			VersionListTTL:    versionListTTL,
		},
		S3: S3Config{
			Bucket: getEnv("S3_BUCKET", ""),
			Region: getEnv("S3_REGION", "eu-central-1"),
		},
		GCP: GCPConfig{
			Bucket:    getEnv("GCP_BUCKET", ""),
			ProjectID: getEnv("GCP_PROJECT_ID", ""),
		},
		Azure: AzureConfig{
			AccountName:      getEnv("AZURE_ACCOUNT_NAME", ""),
			Container:        getEnv("AZURE_CONTAINER", ""),
			ConnectionString: getEnv("AZURE_CONNECTION_STRING", ""),
		},
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// getEnv gets an environment variable or returns a default value
func getEnv(key, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}
