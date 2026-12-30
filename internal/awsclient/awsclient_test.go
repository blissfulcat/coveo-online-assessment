package awsclient

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func isolateAWSEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
}

func TestNewWithStaticCredentials(t *testing.T) {
	isolateAWSEnv(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLEKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret-example-value")

	f, err := New(context.Background(), "", "", "test")
	if err != nil {
		t.Fatalf("New() unexpected error: %v", err)
	}
	if f.DefaultRegion() != FallbackRegion {
		t.Errorf("DefaultRegion() = %q, want %q", f.DefaultRegion(), FallbackRegion)
	}
	if got := f.S3("eu-west-1").Options().Region; got != "eu-west-1" {
		t.Errorf("S3 region = %q, want eu-west-1", got)
	}
	if got := f.CloudWatch("ap-northeast-1").Options().Region; got != "ap-northeast-1" {
		t.Errorf("CloudWatch region = %q, want ap-northeast-1", got)
	}
}

func TestNewWithExplicitRegion(t *testing.T) {
	isolateAWSEnv(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLEKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret-example-value")

	f, err := New(context.Background(), "", "us-west-2", "test")
	if err != nil {
		t.Fatalf("New() unexpected error: %v", err)
	}
	if f.DefaultRegion() != "us-west-2" {
		t.Errorf("DefaultRegion() = %q, want us-west-2", f.DefaultRegion())
	}
}

func TestNewWithoutCredentialsFails(t *testing.T) {
	isolateAWSEnv(t)

	_, err := New(context.Background(), "", "us-east-1", "test")
	if err == nil {
		t.Fatal("New() expected error without credentials, got nil")
	}
	if !strings.Contains(err.Error(), "no usable AWS credentials") {
		t.Errorf("New() error = %q, want substring %q", err, "no usable AWS credentials")
	}
}
