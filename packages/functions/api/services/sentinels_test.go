package services

import (
	"errors"
	"testing"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

// sentinelStubDatabase answers only the reads the state checks make. Any write reaching the
// embedded nil ports.Database would panic, which proves the check refused before writing.
type sentinelStubDatabase struct {
	ports.Database

	library    *domain.Library
	item       *domain.LibraryItem
	collection error
}

func (s sentinelStubDatabase) GetLibrary(string, string) (*domain.Library, error) {
	return s.library, nil
}

func (s sentinelStubDatabase) GetLibraryItem(string, string, string) (*domain.LibraryItem, error) {
	return s.item, nil
}

func (s sentinelStubDatabase) GetCollection(string, string, string) (*domain.Collection, error) {
	return nil, s.collection
}

// okIdp resolves any user name, so the state check after it is what is under test.
type okIdp struct{}

func (okIdp) GetUserIdFromUserName(string) (string, error) { return "uid", nil }

// The handlers turn these sentinels into 404/409 and the web client reacts to the status, so
// a service that loses the sentinel silently turns an expected outcome into a 500.
func TestServices_StateClashesMapToSentinels(t *testing.T) {
	lent := "Marie"
	collectionId := "C1"
	sharedLibrary := &domain.Library{Id: "L", OwnerId: "O", SharedTo: []string{"reader@x.y"}}
	plainLibrary := &domain.Library{Id: "L", OwnerId: "O"}

	tests := []struct {
		name string
		db   sentinelStubDatabase
		call func(s *services) error
		want []error
	}{
		{
			name: "delete a shared library",
			db:   sentinelStubDatabase{library: sharedLibrary},
			call: func(s *services) error { return s.DeleteLibrary(&domain.Library{Id: "L", OwnerId: "O"}) },
			want: []error{domain.ErrConflict},
		},
		{
			name: "share with a reader already shared with",
			db:   sentinelStubDatabase{library: sharedLibrary},
			call: func(s *services) error {
				return s.ShareLibrary(&domain.ShareLibrary{LibraryId: "L", SharedFromUserId: "O", SharedToUserName: "reader@x.y"})
			},
			want: []error{domain.ErrConflict},
		},
		{
			name: "unshare a reader the library is not shared with",
			db:   sentinelStubDatabase{library: sharedLibrary},
			call: func(s *services) error {
				return s.UnshareLibrary(&domain.UnshareLibrary{LibraryId: "L", SharedFromUserId: "O", SharedToUserNames: []string{"other@x.y"}})
			},
			want: []error{domain.ErrShareNotFound, domain.ErrNotFound},
		},
		{
			name: "lend an item already lent",
			db:   sentinelStubDatabase{item: &domain.LibraryItem{Id: "I", LentTo: &lent}},
			call: func(s *services) error { return s.LendItem("O", "L", "I", "Paul") },
			want: []error{domain.ErrConflict},
		},
		{
			name: "return an item that is not lent",
			db:   sentinelStubDatabase{item: &domain.LibraryItem{Id: "I"}},
			call: func(s *services) error { return s.ReturnItem("O", "L", "I", "Marie") },
			want: []error{domain.ErrConflict},
		},
		{
			name: "clear the history of a lent item",
			db:   sentinelStubDatabase{item: &domain.LibraryItem{Id: "I", LentTo: &lent}},
			call: func(s *services) error { return s.DeleteLibraryItemHistory("O", "L", "I") },
			want: []error{domain.ErrConflict},
		},
		{
			name: "create an item in an unknown collection",
			db:   sentinelStubDatabase{library: plainLibrary, collection: domain.ErrCollectionNotFound},
			call: func(s *services) error {
				_, err := s.CreateItem(&domain.LibraryItem{OwnerId: "O", LibraryId: "L", CollectionId: &collectionId})
				return err
			},
			want: []error{domain.ErrCollectionNotFound},
		},
		{
			name: "update an item into an unknown collection",
			db:   sentinelStubDatabase{library: plainLibrary, item: &domain.LibraryItem{Id: "I"}, collection: domain.ErrCollectionNotFound},
			call: func(s *services) error {
				return s.UpdateItem(&domain.LibraryItem{Id: "I", OwnerId: "O", LibraryId: "L", CollectionId: &collectionId}, false)
			},
			want: []error{domain.ErrCollectionNotFound},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call(NewServices(tt.db, nil, okIdp{}, nil))
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Errorf("err = %v, want errors.Is %v", err, want)
				}
			}
		})
	}
}
