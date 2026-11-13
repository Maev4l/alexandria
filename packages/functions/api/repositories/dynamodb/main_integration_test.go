//go:build integration

package dynamodb

import (
	"context"
	"crypto/rand"
	"math/big"
	"os"
	"testing"

	"alexandria.isnan.eu/functions/internal/emulatortest"
	"github.com/aws/aws-sdk-go-v2/aws"
)

// emuCfg lets tests make raw assertions (bypassing the repository) on what was written.
var emuCfg aws.Config

var repo *dynamo

// The table name and secret parameter name are package variables read from the
// environment at load time; the Makefile exports the same values this suite creates.
func TestMain(m *testing.M) {
	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		emuCfg = cfg
		if err := emulatortest.CreateTable(ctx, cfg, tableName); err != nil {
			return err
		}
		// AES-256 needs exactly 32 bytes; random so no fixed key is ever committed.
		key, err := randomKey(32)
		if err != nil {
			return err
		}
		if err := emulatortest.PutSecureParameter(ctx, cfg, secretKeyParam, key); err != nil {
			return err
		}
		repo = NewDynamoDB(emulatortest.Region)
		return nil
	}))
}

func randomKey(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, n)
	for i := range out {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		out[i] = alphabet[idx.Int64()]
	}
	return string(out), nil
}
