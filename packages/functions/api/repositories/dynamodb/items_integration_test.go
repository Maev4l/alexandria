//go:build integration

package dynamodb

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/internal/domain"
	"alexandria.isnan.eu/functions/internal/identifier"
	"alexandria.isnan.eu/functions/internal/persistence"
)

// mustPutLibraryForItems creates the parent library: adding an item increments the
// library's TotalItems, which fails on a library that does not exist.
func mustPutLibraryForItems(t *testing.T) *domain.Library {
	t.Helper()
	l := newLibrary(identifier.NewId(), "Items library")
	mustPutLibrary(t, l)
	return l
}

func newBook(l *domain.Library, title string) *domain.LibraryItem {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return &domain.LibraryItem{
		Id:          identifier.NewId(),
		Title:       title,
		LibraryId:   l.Id,
		LibraryName: l.Name,
		OwnerId:     l.OwnerId,
		OwnerName:   l.OwnerName,
		UpdatedAt:   &now,
		Summary:     "summary of " + title,
		Authors:     []string{"Author One", "Author Two"},
		Isbn:        "9780000000002",
		Type:        domain.ItemBook,
	}
}

func mustPutItem(t *testing.T, i *domain.LibraryItem) {
	t.Helper()
	if err := repo.PutLibraryItem(i); err != nil {
		t.Fatalf("PutLibraryItem(%s): %v", i.Title, err)
	}
}

func itemIds(items []*domain.LibraryItem) []string {
	ids := make([]string, 0, len(items))
	for _, i := range items {
		ids = append(ids, i.Id)
	}
	return ids
}

func TestPutAndGetLibraryItem_RoundTripsBookAndVideo(t *testing.T) {
	l := mustPutLibraryForItems(t)

	book := newBook(l, "Dune")
	mustPutItem(t, book)

	got, err := repo.GetLibraryItem(l.OwnerId, l.Id, book.Id)
	if err != nil {
		t.Fatalf("GetLibraryItem(book): %v", err)
	}
	if got.Id != book.Id || got.Title != book.Title || got.Summary != book.Summary ||
		got.Isbn != book.Isbn || got.Type != domain.ItemBook || got.LibraryName != l.Name ||
		!slices.Equal(got.Authors, book.Authors) {
		t.Errorf("book round trip mismatch: got %+v, want %+v", got, book)
	}
	if got.UpdatedAt == nil || !got.UpdatedAt.Equal(*book.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want %v", got.UpdatedAt, book.UpdatedAt)
	}

	year, minutes, tmdb := 1982, 117, "78"
	video := newBook(l, "Blade Runner")
	video.Type = domain.ItemVideo
	video.Directors = []string{"Ridley Scott"}
	video.Cast = []string{"Harrison Ford", "Rutger Hauer"}
	video.ReleaseYear, video.Duration, video.TmdbId = &year, &minutes, &tmdb
	mustPutItem(t, video)

	gotVideo, err := repo.GetLibraryItem(l.OwnerId, l.Id, video.Id)
	if err != nil {
		t.Fatalf("GetLibraryItem(video): %v", err)
	}
	if gotVideo.Type != domain.ItemVideo ||
		!slices.Equal(gotVideo.Directors, video.Directors) || !slices.Equal(gotVideo.Cast, video.Cast) ||
		gotVideo.ReleaseYear == nil || *gotVideo.ReleaseYear != year ||
		gotVideo.Duration == nil || *gotVideo.Duration != minutes ||
		gotVideo.TmdbId == nil || *gotVideo.TmdbId != tmdb {
		t.Errorf("video round trip mismatch: got %+v, want %+v", gotVideo, video)
	}

	// The transactional put must also have counted both items on the library.
	lib, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if lib.TotalItems != 2 {
		t.Errorf("TotalItems = %d, want 2", lib.TotalItems)
	}
}

func TestUpdateLibraryItem_Unknown_ReturnsItemNotFound(t *testing.T) {
	l := mustPutLibraryForItems(t)
	ghost := newBook(l, "Ghost")

	err := repo.UpdateLibraryItem(ghost)
	if !errors.Is(err, domain.ErrItemNotFound) {
		t.Fatalf("err = %v, want ErrItemNotFound", err)
	}
	// The condition must prevent UpdateItem from upserting a half-built record.
	if rawItemExists(t, persistence.MakeLibraryItemPK(l.OwnerId), persistence.MakeLibraryItemSK(l.Id, ghost.Id)) {
		t.Error("a failed update must not create the item")
	}
}

func TestDeleteLibraryItem_Unknown_ReturnsItemNotFound(t *testing.T) {
	l := mustPutLibraryForItems(t)
	ghost := newBook(l, "Ghost")

	err := repo.DeleteLibraryItem(ghost)
	if !errors.Is(err, domain.ErrItemNotFound) {
		t.Fatalf("err = %v, want ErrItemNotFound", err)
	}

	lib, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if lib.TotalItems != 0 {
		t.Errorf("TotalItems = %d, a rejected delete must not decrement the counter", lib.TotalItems)
	}
}

func TestQueryItemsByLibrary_PaginatesWithAnOpaqueToken(t *testing.T) {
	l := mustPutLibraryForItems(t)
	want := []string{}
	for n := 0; n < 5; n++ {
		i := newBook(l, fmt.Sprintf("Book %d", n))
		mustPutItem(t, i)
		want = append(want, i.Id)
	}

	var seen []string
	token := ""
	pages := 0
	for {
		content, err := repo.QueryItemsByLibrary(l.OwnerId, l.Id, token, 2)
		if err != nil {
			t.Fatalf("QueryItemsByLibrary page %d: %v", pages, err)
		}
		pages++
		seen = append(seen, itemIds(content.Items)...)
		token = content.ContinuationToken
		if token == "" {
			break
		}

		// Plain JSON would let a client forge a position in someone else's partition.
		if json.Valid([]byte(token)) {
			t.Errorf("token %q is plain JSON, want it encrypted", token)
		}
		if raw, err := base64.StdEncoding.DecodeString(token); err == nil && json.Valid(raw) {
			t.Errorf("decoded token is plain JSON, want it encrypted")
		}
		if pages > 5 {
			t.Fatal("pagination does not terminate")
		}
	}

	if pages != 3 {
		t.Errorf("pages = %d, want 3", pages)
	}
	if len(seen) != len(want) {
		t.Fatalf("saw %d items, want %d: %v", len(seen), len(want), seen)
	}
	got := slices.Clone(seen)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("union of pages = %v, want %v (no duplicates, nothing missing)", got, want)
	}
}

func TestQueryItemsByLibrary_RejectsATamperedToken(t *testing.T) {
	l := mustPutLibraryForItems(t)
	for n := 0; n < 3; n++ {
		mustPutItem(t, newBook(l, fmt.Sprintf("Book %d", n)))
	}
	first, err := repo.QueryItemsByLibrary(l.OwnerId, l.Id, "", 1)
	if err != nil || first.ContinuationToken == "" {
		t.Fatalf("first page: token %q, err %v", first.ContinuationToken, err)
	}

	raw, err := base64.StdEncoding.DecodeString(first.ContinuationToken)
	if err != nil {
		t.Fatalf("token is not base64: %v", err)
	}
	flipped := slices.Clone(raw)
	flipped[len(flipped)-1] ^= 0x01

	tokens := map[string]string{
		"flipped byte":       base64.StdEncoding.EncodeToString(flipped),
		"shorter than nonce": base64.StdEncoding.EncodeToString(raw[:3]),
		"not base64":         "%%%not-a-token%%%",
	}
	for name, token := range tokens {
		t.Run(name, func(t *testing.T) {
			if _, err := repo.QueryItemsByLibrary(l.OwnerId, l.Id, token, 1); err == nil {
				t.Error("QueryItemsByLibrary accepted a tampered token")
			}
			if _, err := repo.QueryLibraryContentGrouped(l.OwnerId, l.Id, token, 1); err == nil {
				t.Error("QueryLibraryContentGrouped accepted a tampered token")
			}
		})
	}
}

func TestQueryLibraryContentGrouped_GroupsByCollection(t *testing.T) {
	l := mustPutLibraryForItems(t)
	now := time.Now().UTC().Truncate(time.Millisecond)

	alpha := &domain.Collection{Id: identifier.NewId(), Name: "Alpha", OwnerId: l.OwnerId, LibraryId: l.Id, CreatedAt: &now, UpdatedAt: &now}
	beta := &domain.Collection{Id: identifier.NewId(), Name: "Beta", OwnerId: l.OwnerId, LibraryId: l.Id, CreatedAt: &now, UpdatedAt: &now}
	for _, c := range []*domain.Collection{alpha, beta} {
		if err := repo.PutCollection(c); err != nil {
			t.Fatalf("PutCollection(%s): %v", c.Name, err)
		}
	}

	inCollection := func(title string, c *domain.Collection, order int) *domain.LibraryItem {
		i := newBook(l, title)
		i.CollectionId, i.CollectionName, i.Order = &c.Id, &c.Name, &order
		mustPutItem(t, i)
		return i
	}
	// Inserted out of order: the grouping must follow the sort key, not insertion.
	a2 := inCollection("Alpha two", alpha, 2)
	a1 := inCollection("Alpha one", alpha, 1)
	b1 := inCollection("Beta one", beta, 1)
	loose := newBook(l, "Zeta loose")
	mustPutItem(t, loose)

	content, err := repo.QueryLibraryContentGrouped(l.OwnerId, l.Id, "", 50)
	if err != nil {
		t.Fatalf("QueryLibraryContentGrouped: %v", err)
	}
	if content.ContinuationToken != "" {
		t.Errorf("token = %q, want none on a single page", content.ContinuationToken)
	}
	if len(content.Items) != 3 {
		t.Fatalf("top-level entries = %d, want 3 (2 collections + 1 loose item)", len(content.Items))
	}

	got := content.Items
	if got[0].Id != alpha.Id || got[0].Type != domain.ItemCollection ||
		!slices.Equal(itemIds(got[0].Items), []string{a1.Id, a2.Id}) {
		t.Errorf("entry 0 = %s %v, want Alpha holding [a1 a2]", got[0].Title, itemIds(got[0].Items))
	}
	if got[1].Id != beta.Id || !slices.Equal(itemIds(got[1].Items), []string{b1.Id}) {
		t.Errorf("entry 1 = %s %v, want Beta holding [b1]", got[1].Title, itemIds(got[1].Items))
	}
	if got[2].Id != loose.Id || got[2].Type == domain.ItemCollection {
		t.Errorf("entry 2 = %s, want the loose item last", got[2].Title)
	}
}

func TestGetMatchedItems_ReturnsMoreThanHundredInRequestedOrder(t *testing.T) {
	l := mustPutLibraryForItems(t)

	// 130 forces the repository past BatchGetItem's 100-key ceiling into two requests.
	const total = 130
	keys := make([]domain.IndexItem, 0, total)
	for n := 0; n < total; n++ {
		i := newBook(l, fmt.Sprintf("Book %03d", n))
		mustPutItem(t, i)
		keys = append(keys, domain.IndexItem{
			PK: persistence.MakeLibraryItemPK(l.OwnerId),
			SK: persistence.MakeLibraryItemSK(l.Id, i.Id),
			Id: i.Id,
		})
	}
	// Reversed so the expected order differs from both insertion and sort-key order.
	slices.Reverse(keys)

	got, err := repo.GetMatchedItems(keys)
	if err != nil {
		t.Fatalf("GetMatchedItems: %v", err)
	}
	if len(got) != total {
		t.Fatalf("got %d items, want %d", len(got), total)
	}
	for n, k := range keys {
		if got[n].Id != k.Id {
			t.Fatalf("position %d = %s, want %s", n, got[n].Id, k.Id)
		}
	}
}

func TestItemEvents_PutQueryDelete(t *testing.T) {
	l := mustPutLibraryForItems(t)
	item := newBook(l, "Lent book")
	mustPutItem(t, item)

	// Event keys carry second resolution, so the two events need distinct seconds.
	lentAt := time.Now().UTC().Add(-10 * time.Second)
	returnedAt := lentAt.Add(5 * time.Second)
	if err := repo.PutItemEvent(item, domain.Lent, "Alice", &lentAt); err != nil {
		t.Fatalf("PutItemEvent(lent): %v", err)
	}
	lent, err := repo.GetLibraryItem(l.OwnerId, l.Id, item.Id)
	if err != nil {
		t.Fatalf("GetLibraryItem: %v", err)
	}
	if lent.LentTo == nil || *lent.LentTo != "Alice" {
		t.Errorf("LentTo = %v, want Alice", lent.LentTo)
	}
	if err := repo.PutItemEvent(item, domain.Returned, "Alice", &returnedAt); err != nil {
		t.Fatalf("PutItemEvent(returned): %v", err)
	}
	returned, err := repo.GetLibraryItem(l.OwnerId, l.Id, item.Id)
	if err != nil {
		t.Fatalf("GetLibraryItem: %v", err)
	}
	if returned.LentTo != nil {
		t.Errorf("LentTo = %v, want cleared after the return", *returned.LentTo)
	}

	history, err := repo.QueryItemEvents(item, "", 10)
	if err != nil {
		t.Fatalf("QueryItemEvents: %v", err)
	}
	if len(history.Entries) != 2 ||
		history.Entries[0].Type != domain.Returned || history.Entries[1].Type != domain.Lent {
		t.Fatalf("entries = %+v, want [RETURNED, LENT] (newest first)", history.Entries)
	}

	if err := repo.DeleteItemEvents(item); err != nil {
		t.Fatalf("DeleteItemEvents: %v", err)
	}
	history, err = repo.QueryItemEvents(item, "", 10)
	if err != nil {
		t.Fatalf("QueryItemEvents after delete: %v", err)
	}
	if len(history.Entries) != 0 {
		t.Errorf("entries after delete = %+v, want none", history.Entries)
	}
}

func TestUpdateLibraryItem_PersistsChangesAndResortsGSI1(t *testing.T) {
	l := mustPutLibraryForItems(t)
	book := newBook(l, "Dune")
	mustPutItem(t, book)

	now := time.Now().UTC().Truncate(time.Millisecond)
	changed := *book
	changed.Title = "Children of Dune"
	changed.Summary = "a new summary"
	changed.Authors = []string{"Someone Else"}
	changed.UpdatedAt = &now
	if err := repo.UpdateLibraryItem(&changed); err != nil {
		t.Fatalf("UpdateLibraryItem: %v", err)
	}

	pk, sk := persistence.MakeLibraryItemPK(l.OwnerId), persistence.MakeLibraryItemSK(l.Id, book.Id)
	if got := rawStringAttr(t, pk, sk, "Title"); got != "Children of Dune" {
		t.Errorf("Title = %q", got)
	}
	if got := rawStringAttr(t, pk, sk, "Summary"); got != "a new summary" {
		t.Errorf("Summary = %q", got)
	}
	// The sort key is derived from the title: a stale one would leave the item mis-ordered.
	if got := rawStringAttr(t, pk, sk, "GSI1SK"); got != persistence.MakeLibraryItemGSI1SK("Children of Dune", nil, nil) {
		t.Errorf("GSI1SK = %q, want it rebuilt from the new title", got)
	}
	got, err := repo.GetLibraryItem(l.OwnerId, l.Id, book.Id)
	if err != nil {
		t.Fatalf("GetLibraryItem: %v", err)
	}
	if !slices.Equal(got.Authors, []string{"Someone Else"}) {
		t.Errorf("Authors = %v", got.Authors)
	}
}

func TestDeleteLibraryItem_RemovesTheItemAndDecrementsTotalItems(t *testing.T) {
	l := mustPutLibraryForItems(t)
	keep, drop := newBook(l, "Keep"), newBook(l, "Drop")
	mustPutItem(t, keep)
	mustPutItem(t, drop)

	if err := repo.DeleteLibraryItem(drop); err != nil {
		t.Fatalf("DeleteLibraryItem: %v", err)
	}

	if rawItemExists(t, persistence.MakeLibraryItemPK(l.OwnerId), persistence.MakeLibraryItemSK(l.Id, drop.Id)) {
		t.Error("the deleted item is still in the table")
	}
	if !rawItemExists(t, persistence.MakeLibraryItemPK(l.OwnerId), persistence.MakeLibraryItemSK(l.Id, keep.Id)) {
		t.Error("the other item was deleted too")
	}
	lib, err := repo.GetLibrary(l.OwnerId, l.Id)
	if err != nil {
		t.Fatalf("GetLibrary: %v", err)
	}
	if lib.TotalItems != 1 {
		t.Errorf("TotalItems = %d, want 1", lib.TotalItems)
	}
}
