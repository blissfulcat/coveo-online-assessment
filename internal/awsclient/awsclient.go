// Package awsclient builds AWS SDK clients from the standard credential chain.
// The tool is read-only; no client created here is used for mutating calls.
package awsclient

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// FallbackRegion is used when no region is configured. For the standard AWS
// partition, ListBuckets works against any region.
const FallbackRegion = "us-east-1"

// Factory creates per-region clients that share one credential configuration.
type Factory struct {
	cfg aws.Config
}

// New loads configuration (environment, shared files, SSO, instance roles...) and
// verifies credentials can be resolved so failures are reported up front.
func New(ctx context.Context, profile, region, appVersion string) (*Factory, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		// Adaptive retry backs off client-side when S3 or CloudWatch throttle us.
		awsconfig.WithRetryMode(aws.RetryModeAdaptive),
		awsconfig.WithRetryMaxAttempts(10),
		awsconfig.WithAppID("s3stat/" + appVersion),
	}
	if profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("loading AWS configuration: %w", err)
	}
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("no usable AWS credentials (set AWS_PROFILE/--profile, environment keys, or run 'aws sso login'): %w", err)
	}
	if cfg.Region == "" {
		cfg.Region = FallbackRegion
	}
	return &Factory{cfg: cfg}, nil
}

// DefaultRegion is the region used for account-level calls.
func (f *Factory) DefaultRegion() string { return f.cfg.Region }

// S3 returns an S3 client bound to the given region.
func (f *Factory) S3(region string) *s3.Client {
	return s3.NewFromConfig(f.cfg, func(o *s3.Options) { o.Region = region })
}

// CloudWatch returns a CloudWatch client bound to the given region. S3 storage
// metrics are published in the bucket's own region.
func (f *Factory) CloudWatch(region string) *cloudwatch.Client {
	return cloudwatch.NewFromConfig(f.cfg, func(o *cloudwatch.Options) { o.Region = region })
}
