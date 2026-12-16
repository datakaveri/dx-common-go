package s3

// Config holds settings for connecting to S3 or MinIO.
type Config struct {
	// Provider is "s3" for AWS or "minio" for a local MinIO instance.
	Provider        string `mapstructure:"provider"`
	Endpoint        string `mapstructure:"endpoint"`
	Region          string `mapstructure:"region"`
	AccessKeyID     string `mapstructure:"access_key_id"`
	SecretAccessKey string `mapstructure:"secret_access_key"`
	Bucket          string `mapstructure:"bucket"`
	UseSSL          bool   `mapstructure:"use_ssl"`
	ForcePathStyle  bool   `mapstructure:"force_path_style"`

	// PublicEndpoint is the address the presigned URLs name, for when the
	// service reaches the store at an address its users cannot (a Docker-
	// internal http://minio:9000 behind a browser-facing http://localhost:9002).
	// Empty: presigned URLs use Endpoint, as before. Signing is offline and
	// covers the host, so the URL must name the address the client will use.
	// The legacy Node files-connect called this S3_EXTERNAL_URL.
	PublicEndpoint string `mapstructure:"public_endpoint"`
}
