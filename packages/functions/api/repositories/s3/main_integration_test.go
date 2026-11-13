//go:build integration

package storage

import (
	"context"
	"os"
	"testing"

	"alexandria.isnan.eu/functions/internal/emulatortest"
	"github.com/aws/aws-sdk-go-v2/aws"
)

// emuCfg lets tests make raw assertions (bypassing the adapter) on what was written.
var emuCfg aws.Config

var store *objectstorage

// The pictures and index buckets are the same bucket in the Makefile; the bucket name is a
// package variable read at load time, so this suite creates exactly that bucket.
func TestMain(m *testing.M) {
	// The index-items integration suite writes the same bucket from another package, and
	// `go test` runs packages in parallel: distinct object names keep the two from racing.
	// These are read per call, so setting them here is early enough.
	_ = os.Setenv("GLOBAL_INDEX_FILE_NAME", "api-storage-global-index.tar.gz")
	_ = os.Setenv("SHARE_LIBRARIES_FILE_NAME", "api-storage-shared-libraries.json")

	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		emuCfg = cfg
		if err := emulatortest.CreateBucket(ctx, cfg, bucketName); err != nil {
			return err
		}
		store = NewObjectStorage(emulatortest.Region)
		return nil
	}))
}
