package services

import (
	"errors"
	"testing"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

// collectionStubDatabase answers only the calls the collection rules make.
type collectionStubDatabase struct {
	ports.Database

	byName  *domain.Collection
	current *domain.Collection
	getErr  error
	puts    int
}

func (s *collectionStubDatabase) GetCollectionByName(string, string, string) (*domain.Collection, error) {
	return s.byName, nil
}

func (s *collectionStubDatabase) GetCollection(string, string, string) (*domain.Collection, error) {
	return s.current, s.getErr
}

func (s *collectionStubDatabase) PutCollection(*domain.Collection) error {
	s.puts++
	return nil
}

func TestCreateCollection_DuplicateName_ReturnsConflict(t *testing.T) {
	db := &collectionStubDatabase{byName: &domain.Collection{Id: "C1", Name: "Sagas"}}
	s := NewServices(db, nil, nil, nil)

	_, err := s.CreateCollection(&domain.Collection{OwnerId: "O", LibraryId: "L", Name: "Sagas"})

	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict (the web client intercepts the 409)", err)
	}
	if db.puts != 0 {
		t.Error("a duplicate name must not be written")
	}
}

func TestUpdateCollection_RenameToExistingName_ReturnsConflict(t *testing.T) {
	db := &collectionStubDatabase{
		current: &domain.Collection{Id: "C1", Name: "Old"},
		byName:  &domain.Collection{Id: "C2", Name: "Taken"},
	}
	s := NewServices(db, nil, nil, nil)

	err := s.UpdateCollection(&domain.Collection{Id: "C1", OwnerId: "O", LibraryId: "L", Name: "Taken"})

	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestUpdateCollection_Unknown_ReturnsCollectionNotFound(t *testing.T) {
	db := &collectionStubDatabase{getErr: domain.ErrCollectionNotFound}
	s := NewServices(db, nil, nil, nil)

	err := s.UpdateCollection(&domain.Collection{Id: "C1", OwnerId: "O", LibraryId: "L", Name: "X"})

	if !errors.Is(err, domain.ErrCollectionNotFound) {
		t.Fatalf("err = %v, want ErrCollectionNotFound", err)
	}
}
