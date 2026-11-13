//go:build integration

package dynamodb

import (
	"context"
	"errors"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/internal/domain"
	"alexandria.isnan.eu/functions/internal/identifier"
	"alexandria.isnan.eu/functions/internal/persistence"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func newLibrary(ownerId, name string) *domain.Library {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return &domain.Library{
		Id:          identifier.NewId(),
		Name:        name,
		Description: "description of " + name,
		OwnerId:     ownerId,
		OwnerName:   "owner-" + ownerId,
		UpdatedAt:   &now,
	}
}

func mustPutLibrary(t *testing.T, l *domain.Library) {
	t.Helper()
	if err := repo.PutLibrary(l); err != nil {
		t.Fatalf("PutLibrary: %v", err)
	}
}

// rawItemExists reads through the SDK directly so assertions do not depend on the
// repository code under test.
func rawItemExists(t *testing.T, pk, sk string) bool {
	t.Helper()
	out, err := awsddb.NewFromConfig(emuCfg).GetItem(context.Background(), &awsddb.GetItemInput{
		TableName:      aws.String(tableName),
		ConsistentRead: aws.Bool(true),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: pk},
			"SK": &types.AttributeValueMemberS{Value: sk},
		},
	})
	if err != nil {
		t.Fatalf("raw GetItem: %v", err)
	}
	return out.Item != nil
}

func TestPutAndGetLibrary_RoundTrips(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Science fiction")
	mustPutLibrary(t, l)

	got, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if got.Id != l.Id || got.Name != l.Name || got.Description != l.Description ||
		got.OwnerId != l.OwnerId || got.OwnerName != l.OwnerName {
		t.Errorf("round trip mismatch: got %+v, want %+v", got, l)
	}
	if got.UpdatedAt == nil || !got.UpdatedAt.Equal(*l.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want %v", got.UpdatedAt, l.UpdatedAt)
	}
	if got.TotalItems != 0 || len(got.SharedTo) != 0 {
		t.Errorf("a new library has no items and no shares, got %+v", got)
	}
}

func TestGetLibrary_Unknown_ReturnsLibraryNotFound(t *testing.T) {
	_, err := repo.GetLibrary(identifier.NewId(), identifier.NewId())
	if !errors.Is(err, domain.ErrLibraryNotFound) {
		t.Fatalf("err = %v, want ErrLibraryNotFound", err)
	}
}

func TestUpdateLibrary_Unknown_ReturnsLibraryNotFound(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Ghost")
	err := repo.UpdateLibrary(l)
	if !errors.Is(err, domain.ErrLibraryNotFound) {
		t.Fatalf("err = %v, want ErrLibraryNotFound", err)
	}
	if rawItemExists(t, persistence.MakeLibraryPK(l.OwnerId), persistence.MakeLibrarySK(l.Id)) {
		t.Error("UpdateLibrary must not create the library")
	}
}

func TestQueryLibraries_ReturnsOnlyTheOwnersLibrariesInGSI1Order(t *testing.T) {
	owner, other := identifier.NewId(), identifier.NewId()
	c := newLibrary(owner, "Charlie")
	a := newLibrary(owner, "Alpha")
	b := newLibrary(owner, "Bravo")
	foreign := newLibrary(other, "Aardvark")
	for _, l := range []*domain.Library{c, a, b, foreign} {
		mustPutLibrary(t, l)
	}

	got, err := repo.QueryLibraries(owner)
	if err != nil {
		t.Fatalf("QueryLibraries: %v", err)
	}
	var ids []string
	for _, l := range got {
		ids = append(ids, l.Id)
	}
	want := []string{a.Id, b.Id, c.Id}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}
}

func TestDeleteLibrary_RemovesTheLibraryAndItsItems(t *testing.T) {
	l := newLibrary(identifier.NewId(), "To delete")
	mustPutLibrary(t, l)
	now := time.Now().UTC()
	for _, title := range []string{"First", "Second"} {
		item := &domain.LibraryItem{
			Id: identifier.NewId(), Title: title, LibraryId: l.Id, LibraryName: l.Name,
			OwnerId: l.OwnerId, OwnerName: l.OwnerName, UpdatedAt: &now, Type: domain.ItemBook,
		}
		if err := repo.PutLibraryItem(item); err != nil {
			t.Fatalf("PutLibraryItem: %v", err)
		}
	}

	if err := repo.DeleteLibrary(l); err != nil {
		t.Fatalf("DeleteLibrary: %v", err)
	}

	out, err := awsddb.NewFromConfig(emuCfg).Query(context.Background(), &awsddb.QueryInput{
		TableName:              aws.String(tableName),
		ConsistentRead:         aws.Bool(true),
		KeyConditionExpression: aws.String("PK = :pk and begins_with(SK, :sk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": &types.AttributeValueMemberS{Value: persistence.MakeLibraryPK(l.OwnerId)},
			":sk": &types.AttributeValueMemberS{Value: persistence.MakeLibrarySK(l.Id)},
		},
	})
	if err != nil {
		t.Fatalf("raw Query: %v", err)
	}
	if len(out.Items) != 0 {
		t.Errorf("%d records remain after DeleteLibrary", len(out.Items))
	}
}

func newShare(l *domain.Library, sharedToId, sharedToName string) *domain.ShareLibrary {
	now := time.Now().UTC()
	return &domain.ShareLibrary{
		SharedFromUserId:   l.OwnerId,
		SharedFromUserName: l.OwnerName,
		SharedToUserId:     sharedToId,
		SharedToUserName:   sharedToName,
		LibraryId:          l.Id,
		UpdatedAt:          &now,
	}
}

func TestShareLibrary_MaterialisesShareAndAppendsSharedTo(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Shared")
	mustPutLibrary(t, l)
	sharedTo := identifier.NewId()

	if err := repo.ShareLibrary(newShare(l, sharedTo, "reader")); err != nil {
		t.Fatalf("ShareLibrary: %v", err)
	}

	ownerId, err := repo.GetSharedLibrary(sharedTo, l.Id)
	if err != nil || ownerId != l.OwnerId {
		t.Fatalf("GetSharedLibrary = %q, %v; want %q", ownerId, err, l.OwnerId)
	}
	got, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if len(got.SharedTo) != 1 || got.SharedTo[0] != "reader" {
		t.Errorf("SharedTo = %v, want [reader]", got.SharedTo)
	}
}

func TestShareLibrary_UnknownLibrary_ReturnsNotFoundAndWritesNothing(t *testing.T) {
	// A library deleted between the service's lookup and the transaction must not be
	// resurrected as a bare record carrying only SharedTo.
	ghost := newLibrary(identifier.NewId(), "Ghost")
	sharedTo := identifier.NewId()

	err := repo.ShareLibrary(newShare(ghost, sharedTo, "reader"))
	if !errors.Is(err, domain.ErrLibraryNotFound) {
		t.Fatalf("err = %v, want ErrLibraryNotFound", err)
	}
	if rawItemExists(t, persistence.MakeLibraryPK(ghost.OwnerId), persistence.MakeLibrarySK(ghost.Id)) {
		t.Error("a phantom library record was created")
	}
	if rawItemExists(t, persistence.MakeSharedLibraryPK(sharedTo), persistence.MakeSharedLibrarySK(ghost.Id)) {
		t.Error("the share record was written although the transaction must be atomic")
	}
}

func TestUnshareLibrary_RemovesShare(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Shared")
	mustPutLibrary(t, l)
	sharedTo := identifier.NewId()
	if err := repo.ShareLibrary(newShare(l, sharedTo, "reader")); err != nil {
		t.Fatalf("ShareLibrary: %v", err)
	}

	err := repo.UnshareLibrary(&domain.UnshareLibrary{
		SharedFromUserId: l.OwnerId,
		SharedToUserIds:  []string{sharedTo},
		LibraryId:        l.Id,
		NewSharedToList:  []string{},
	})
	if err != nil {
		t.Fatalf("UnshareLibrary: %v", err)
	}

	ownerId, err := repo.GetSharedLibrary(sharedTo, l.Id)
	if err != nil || ownerId != "" {
		t.Errorf("GetSharedLibrary = %q, %v; want empty", ownerId, err)
	}
	got, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if len(got.SharedTo) != 0 {
		t.Errorf("SharedTo = %v, want empty", got.SharedTo)
	}
}

func TestUnshareLibrary_NotShared_ReturnsShareNotFound(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Private")
	mustPutLibrary(t, l)

	err := repo.UnshareLibrary(&domain.UnshareLibrary{
		SharedFromUserId: l.OwnerId,
		SharedToUserIds:  []string{identifier.NewId()},
		LibraryId:        l.Id,
		NewSharedToList:  []string{},
	})
	if !errors.Is(err, domain.ErrShareNotFound) {
		t.Fatalf("err = %v, want ErrShareNotFound", err)
	}
}

func TestGetSharedLibrary_NotShared_ReturnsEmpty(t *testing.T) {
	// Callers rely on ("", nil) to fall back to the owned-library lookup.
	ownerId, err := repo.GetSharedLibrary(identifier.NewId(), identifier.NewId())
	if err != nil || ownerId != "" {
		t.Fatalf("GetSharedLibrary = %q, %v; want \"\", nil", ownerId, err)
	}
}
