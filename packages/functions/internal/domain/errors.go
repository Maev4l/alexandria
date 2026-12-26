package domain

import (
	"errors"
	"fmt"
)

// ErrNotFound and ErrConflict are the categories the HTTP layer maps to a status
// (404 and 409). ErrUnavailable says that an outside source did not answer, so
// that trying again may work. Every other error is an infrastructure failure (500).
// Callers match with errors.Is, so any wrapping with %w keeps the category.
var (
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrUnavailable = errors.New("unavailable")
)

// Typed not-found errors keep the entity in the message for logs while still
// matching ErrNotFound. Conflicts are wrapped where raised, with the reason:
// fmt.Errorf("%w: already shared", domain.ErrConflict).
var (
	ErrLibraryNotFound    = fmt.Errorf("library %w", ErrNotFound)
	ErrItemNotFound       = fmt.Errorf("item %w", ErrNotFound)
	ErrCollectionNotFound = fmt.Errorf("collection %w", ErrNotFound)
	ErrUserNotFound       = fmt.Errorf("user %w", ErrNotFound)
	ErrShareNotFound      = fmt.Errorf("share %w", ErrNotFound)
)
