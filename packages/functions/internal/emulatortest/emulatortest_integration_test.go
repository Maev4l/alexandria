//go:build integration

package emulatortest_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"alexandria.isnan.eu/functions/internal/emulatortest"
)

const (
	smokeTable  = "alexandria"
	smokeBucket = "alexandria-test"
)

func TestMain(m *testing.M) {
	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		if err := emulatortest.CreateTable(ctx, cfg, smokeTable); err != nil {
			return err
		}
		return emulatortest.CreateBucket(ctx, cfg, smokeBucket)
	}))
}

func randomId(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// Proves the production construction path (LoadDefaultConfig + region, as every adapter
// does) is redirected by the Makefile environment alone, and that S3 resolves path-style
// on an IP endpoint.
func TestProductionClientsReachTheEmulator(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(os.Getenv("REGION")))
	if err != nil {
		t.Fatal(err)
	}

	id := randomId(t)
	ddb := dynamodb.NewFromConfig(cfg)
	key := map[string]ddbtypes.AttributeValue{
		"PK": &ddbtypes.AttributeValueMemberS{Value: "SMOKE#" + id},
		"SK": &ddbtypes.AttributeValueMemberS{Value: "ROW"},
	}
	if _, err := ddb.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(smokeTable), Item: key}); err != nil {
		t.Fatalf("put item: %v", err)
	}
	got, err := ddb.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(smokeTable), Key: key})
	if err != nil {
		t.Fatalf("get item: %v", err)
	}
	if pk, ok := got.Item["PK"].(*ddbtypes.AttributeValueMemberS); !ok || pk.Value != "SMOKE#"+id {
		t.Fatalf("unexpected item: %v", got.Item)
	}

	client := s3.NewFromConfig(cfg)
	objectKey := "smoke/" + id
	body := []byte("hello " + id)
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(smokeBucket), Key: aws.String(objectKey), Body: bytes.NewReader(body)}); err != nil {
		t.Fatalf("put object: %v", err)
	}
	obj, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(smokeBucket), Key: aws.String(objectKey)})
	if err != nil {
		t.Fatalf("get object: %v", err)
	}
	defer func() { _ = obj.Body.Close() }()
	read, err := io.ReadAll(obj.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read, body) {
		t.Fatalf("object body = %q, want %q", read, body)
	}
}

// A developer shell with AWS_PROFILE or SSO variables must never lead to real AWS: the
// refusal has to happen before any request is sent.
func TestConfigRefusesANonLoopbackEndpoint(t *testing.T) {
	t.Setenv("AWS_ENDPOINT_URL", "https://dynamodb.eu-central-1.amazonaws.com")
	_, err := emulatortest.Config(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not a local emulator endpoint") {
		t.Fatalf("Config error = %v, want a refusal naming a non-local endpoint", err)
	}
}

// The skip is the contract that keeps an emulator gap from failing the suite, and a real
// error must never be swallowed by it.
func TestSkipIfUnsupportedSkipsOnNotImplemented(t *testing.T) {
	notImplemented := &smithy.GenericAPIError{Code: "NotImplemented", Message: "operation is not implemented"}

	skipped := true
	t.Run("not implemented", func(t *testing.T) {
		emulatortest.SkipIfUnsupported(t, notImplemented, "gamelift:ListFleets")
		skipped = false
	})
	if !skipped {
		t.Fatal("SkipIfUnsupported did not skip on NotImplemented")
	}

	reached := false
	t.Run("other error", func(t *testing.T) {
		emulatortest.SkipIfUnsupported(t, &smithy.GenericAPIError{Code: "ValidationException", Message: "bad"}, "dynamodb:Query")
		reached = true
	})
	if !reached {
		t.Fatal("SkipIfUnsupported skipped on an error that is not NotImplemented")
	}
}
