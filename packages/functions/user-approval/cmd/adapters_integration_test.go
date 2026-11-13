//go:build integration

package main

import (
	"context"
	"errors"
	"os"
	"testing"

	"alexandria.isnan.eu/functions/internal/emulatortest"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/google/uuid"
)

var (
	emuCfg   aws.Config
	poolId   string
	topicArn string
)

func TestMain(m *testing.M) {
	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		emuCfg = cfg
		var err error
		if poolId, err = emulatortest.CreateUserPool(ctx, cfg, "alexandria-approval"); err != nil {
			return err
		}
		topicArn, err = emulatortest.CreateTopic(ctx, cfg, "alerting-events")
		return err
	}))
}

func newPendingUser(t *testing.T, approved string) string {
	t.Helper()
	username := uuid.NewString()
	err := emulatortest.CreateUser(context.Background(), emuCfg, poolId, username, map[string]string{
		"email":           username + "@example.com",
		"custom:Approved": approved,
	})
	if err != nil {
		t.Fatal(err)
	}
	return username
}

func approval(t *testing.T, username string) string {
	t.Helper()
	v, _, err := emulatortest.UserAttribute(context.Background(), emuCfg, poolId, username, "custom:Approved")
	if err != nil {
		t.Fatalf("read custom:Approved: %v", err)
	}
	return v
}

func TestApproveUser_SetsApprovedTrue(t *testing.T) {
	u := newPendingUser(t, "false")

	if err := newCognito(emulatortest.Region, poolId).ApproveUser(u); err != nil {
		t.Fatalf("ApproveUser: %v", err)
	}
	if got := approval(t, u); got != "true" {
		t.Errorf("custom:Approved = %q, want \"true\"", got)
	}
}

func TestDeleteUser_RemovesUser(t *testing.T) {
	u := newPendingUser(t, "false")

	if err := newCognito(emulatortest.Region, poolId).DeleteUser(u); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	_, _, err := emulatortest.UserAttribute(context.Background(), emuCfg, poolId, u, "custom:Approved")
	var notFound *types.UserNotFoundException
	if !errors.As(err, &notFound) {
		t.Errorf("err = %v, want UserNotFoundException", err)
	}
}

func TestIsApproved_ReflectsAttribute(t *testing.T) {
	c := newCognito(emulatortest.Region, poolId)
	for approved, want := range map[string]bool{"true": true, "false": false} {
		got, err := c.IsApproved(newPendingUser(t, approved))
		if err != nil {
			t.Fatalf("IsApproved(%s): %v", approved, err)
		}
		if got != want {
			t.Errorf("IsApproved with custom:Approved=%s = %v, want %v", approved, got, want)
		}
	}
}

func TestNotify_PublishesToTopic(t *testing.T) {
	if err := newNotifier(emulatortest.Region, topicArn).Notify("new user", "someone signed up"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
}
