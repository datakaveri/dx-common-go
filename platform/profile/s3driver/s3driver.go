// Package s3driver is the stack's object-storage drivers for MinIO and
// Amazon S3.
//
// It lives apart from package profile so that only services that import it
// link the AWS SDK (about 10 MB of binary). Add one to a profile, then turn
// it on in config.yaml:
//
//	Profile: profile.DX().With(s3driver.MinIO)
//
//	# config.yaml
//	stack:
//	  storage: minio
package s3driver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/datakaveri/dx-common-go/platform/stack"
	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/s3"
)

var (
	// MinIO is object storage on MinIO. Block `minio:` (endpoint, bucket,
	// access_key_id, secret_access_key, use_ssl, public_endpoint); bucket is
	// required and must exist.
	MinIO = s3Driver("minio", "MinIO", map[string]any{"endpoint": "localhost:9000", "force_path_style": true})

	// S3 is object storage on Amazon S3. Block `s3:` (region, bucket,
	// credentials; endpoint only for another S3-compatible service).
	S3 = s3Driver("s3", "Amazon S3", nil)
)

type s3Config struct {
	s3.Config `mapstructure:",squash"`
}

func (c s3Config) Validate() error {
	if strings.TrimSpace(c.Bucket) == "" {
		return errors.New("bucket is required")
	}
	return nil
}

func s3Driver(name, summary string, defaults map[string]any) stack.Driver {
	return stack.Driver{
		Kind: stack.Storage, Name: name, Summary: summary, Defaults: defaults,
		Config: func() any { return new(s3Config) },
		Open: func(ctx context.Context, env *stack.Env) (*stack.Unit, error) {
			var cfg s3Config
			if err := env.Config(&cfg); err != nil {
				return nil, err
			}
			st, err := s3.Open(cfg.Config) //nolint:contextcheck // the S3 client builder takes no context; Check below dials with ctx
			if err != nil {
				return nil, err
			}
			// Fail the boot on a wrong endpoint, wrong credentials or a
			// missing bucket, not on the first upload.
			checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := st.Check(checkCtx); err != nil {
				where := cfg.Endpoint
				if where == "" {
					where = "Amazon S3"
				}
				return nil, fmt.Errorf("bucket %q at %s does not exist or these credentials cannot read it: %w",
					cfg.Bucket, where, err)
			}
			return &stack.Unit{Value: storage.Store(st), Check: st.Check,
				Close: func(context.Context) error { return st.Close() }}, nil
		},
	}
}
