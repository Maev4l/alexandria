//go:build integration

package dynamodb

import (
	"errors"
	"slices"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/internal/domain"
	"alexandria.isnan.eu/functions/internal/identifier"
)

func newCollection(l *domain.Library, name string) *domain.Collection {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return &domain.Collection{
		Id:          identifier.NewId(),
		Name:        name,
		Description: "description of " + name,
		OwnerId:     l.OwnerId,
		LibraryId:   l.Id,
		CreatedAt:   &now,
		UpdatedAt:   &now,
	}
}

func mustPutCollection(t *testing.T, c *domain.Collection) {
	t.Helper()
	if err := repo.PutCollection(c); err != nil {
		t.Fatalf("PutCollection(%s): %v", c.Name, err)
	}
}

func TestGetCollection_Unknown_ReturnsCollectionNotFound(t *testing.T) {
	c, err := repo.GetCollection(identifier.NewId(), identifier.NewId(), identifier.NewId())
	if !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Fatalf("err = %v, want ErrCollectionNotFound", err)
	}
	if c != nil {
		t.Errorf("collection = %+v, want nil", c)
	}
}

func TestUpdateCollection_Unknown_ReturnsCollectionNotFound(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Ghost parent")
	c := newCollection(l, "Ghost")

	err := repo.UpdateCollection(c)
	if !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Fatalf("err = %v, want ErrCollectionNotFound", err)
	}
	if _, err := repo.GetCollection(c.OwnerId, c.LibraryId, c.Id); !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Errorf("UpdateCollection must not create the collection, Get err = %v", err)
	}
}

func TestDeleteCollection_Unknown_ReturnsCollectionNotFound(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Ghost parent")

	err := repo.DeleteCollection(newCollection(l, "Ghost"))
	if !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Fatalf("err = %v, want ErrCollectionNotFound", err)
	}
}

func TestGetCollectionByName_FindsExactNameViaGSI1(t *testing.T) {
	l := mustPutLibraryForItems(t)
	want := newCollection(l, "Foundation")
	mustPutCollection(t, want)
	mustPutCollection(t, newCollection(l, "Foundation and Empire"))

	got, err := repo.GetCollectionByName(l.OwnerId, l.Id, "Foundation")
	if err != nil {
		t.Fatalf("GetCollectionByName: %v", err)
	}
	if got == nil || got.Id != want.Id {
		t.Fatalf("got %+v, want collection %s", got, want.Id)
	}

	// Absence is the duplicate check's normal answer, not an error.
	missing, err := repo.GetCollectionByName(l.OwnerId, l.Id, "Nope")
	if err != nil || missing != nil {
		t.Errorf("unknown name = (%+v, %v), want (nil, nil)", missing, err)
	}
}

func TestQueryCollectionsByLibrary_ReturnsOnlyThatLibrary(t *testing.T) {
	owner := identifier.NewId()
	a := newLibrary(owner, "A")
	b := newLibrary(owner, "B")
	mustPutLibrary(t, a)
	mustPutLibrary(t, b)
	inA1, inA2, inB := newCollection(a, "A1"), newCollection(a, "A2"), newCollection(b, "B1")
	for _, c := range []*domain.Collection{inA1, inA2, inB} {
		mustPutCollection(t, c)
	}

	got, err := repo.QueryCollectionsByLibrary(owner, a.Id)
	if err != nil {
		t.Fatalf("QueryCollectionsByLibrary: %v", err)
	}
	ids := []string{}
	for _, c := range got {
		ids = append(ids, c.Id)
	}
	slices.Sort(ids)
	want := []string{inA1.Id, inA2.Id}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
}

func TestIncrementCollectionItemCount_AddsDelta(t *testing.T) {
	l := mustPutLibraryForItems(t)
	c := newCollection(l, "Counted")
	mustPutCollection(t, c)

	for _, delta := range []int{2, -1} {
		if err := repo.IncrementCollectionItemCount(c.OwnerId, c.LibraryId, c.Id, delta); err != nil {
			t.Fatalf("IncrementCollectionItemCount(%d): %v", delta, err)
		}
	}

	got, err := repo.GetCollection(c.OwnerId, c.LibraryId, c.Id)
	if err != nil {
		t.Fatalf("GetCollection: %v", err)
	}
	if got.ItemCount != 1 {
		t.Errorf("ItemCount = %d, want 1", got.ItemCount)
	}
}

func TestGetMaxOrderInCollection_ReturnsHighestOrder(t *testing.T) {
	l := mustPutLibraryForItems(t)
	c := newCollection(l, "Ordered")
	mustPutCollection(t, c)
	other := newCollection(l, "Other")
	mustPutCollection(t, other)

	add := func(title string, col *domain.Collection, order int) {
		i := newBook(l, title)
		i.CollectionId = &col.Id
		i.CollectionName = &col.Name
		i.Order = &order
		mustPutItem(t, i)
	}
	add("one", c, 1)
	add("three", c, 3)
	add("two", c, 2)
	add("elsewhere", other, 9)

	got, err := repo.GetMaxOrderInCollection(l.OwnerId, l.Id, c.Id)
	if err != nil {
		t.Fatalf("GetMaxOrderInCollection: %v", err)
	}
	if got != 3 {
		t.Errorf("max order = %d, want 3 (items of other collections are ignored)", got)
	}

	empty, err := repo.GetMaxOrderInCollection(l.OwnerId, l.Id, identifier.NewId())
	if err != nil || empty != 0 {
		t.Errorf("empty collection = (%d, %v), want (0, nil)", empty, err)
	}
}

func TestUpdateCollection_PersistsNameAndDescription(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Parent")
	mustPutLibrary(t, l)
	c := newCollection(l, "Old name")
	mustPutCollection(t, c)

	now := time.Now().UTC().Truncate(time.Millisecond)
	renamed := *c
	renamed.Name = "New name"
	renamed.Description = "new description"
	renamed.UpdatedAt = &now
	if err := repo.UpdateCollection(&renamed); err != nil {
		t.Fatalf("UpdateCollection: %v", err)
	}

	got, err := repo.GetCollection(c.OwnerId, c.LibraryId, c.Id)
	if err != nil {
		t.Fatalf("GetCollection: %v", err)
	}
	if got.Name != "New name" || got.Description != "new description" {
		t.Errorf("collection = %q / %q, want the new values", got.Name, got.Description)
	}
	// The by-name lookup runs on GSI1SK, so it proves the sort key followed the rename.
	if byName, err := repo.GetCollectionByName(c.OwnerId, c.LibraryId, "New name"); err != nil || byName == nil || byName.Id != c.Id {
		t.Errorf("GetCollectionByName(new) = %+v, %v; want the renamed collection", byName, err)
	}
}

func TestDeleteCollection_RemovesTheRow(t *testing.T) {
	l := newLibrary(identifier.NewId(), "Parent")
	mustPutLibrary(t, l)
	c := newCollection(l, "Doomed")
	mustPutCollection(t, c)

	if err := repo.DeleteCollection(c); err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}
	if _, err := repo.GetCollection(c.OwnerId, c.LibraryId, c.Id); !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Fatalf("Get after delete err = %v, want ErrCollectionNotFound", err)
	}
}
