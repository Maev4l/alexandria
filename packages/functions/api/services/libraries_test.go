package services

import (
	"errors"
	"fmt"
	"testing"

	"alexandria.isnan.eu/functions/internal/domain"
)

type stubIdp struct{ err error }

func (s stubIdp) GetUserIdFromUserName(string) (string, error) { return "", s.err }

// An unknown recipient must surface as a not-found (404) before any library is touched.
func TestShareLibrary_UnknownUser_IsNotFound(t *testing.T) {
	idpErr := fmt.Errorf("%w: no user with email x@y.z", domain.ErrUserNotFound)
	s := NewServices(nil, nil, stubIdp{err: idpErr}, nil)

	err := s.ShareLibrary(&domain.ShareLibrary{SharedToUserName: "x@y.z", LibraryId: "LIB1"})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want it to wrap domain.ErrNotFound", err)
	}
}
