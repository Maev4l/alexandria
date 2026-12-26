package ports

import (
	"context"
	"time"

	"alexandria.isnan.eu/functions/internal/domain"
)

// BookOutcome says how a source ended. "Not found" and "failed" are kept apart: only
// the first one means that the source does not know the book.
type BookOutcome string

const (
	BookFound     BookOutcome = "found"
	BookNotFound  BookOutcome = "not found"
	BookFailed    BookOutcome = "failed"
	BookCancelled BookOutcome = "cancelled"
	BookSkipped   BookOutcome = "skipped"
)

// BookAnswer is what one source says about one book.
type BookAnswer struct {
	Outcome BookOutcome
	Book    domain.BookRecord // only when found
	Status  int               // 0 when no HTTP answer came
	Err     error             // only when failed
}

// BookSource is one place to look a book up.
type BookSource interface {
	Name() string
	// Timeout covers all the requests of a lookup, reading the answers included.
	Timeout() time.Duration
	Lookup(ctx context.Context, code domain.BookCode) BookAnswer
}

// VideoResolver resolves video metadata from external sources
type VideoResolver interface {
	// ResolveByTitle searches for videos by title
	ResolveByTitle(title string, ch chan []domain.ResolvedVideo)
	Name() string
}

type Services interface {
	// ResolveBook returns nil, nil for an unknown book, and an error matching
	// domain.ErrUnavailable when the sources that could know it did not answer
	ResolveBook(code string) (*domain.ResolvedBook, error)
	// ResolveVideo resolves video metadata from title (extracted via OCR or manual input)
	ResolveVideo(title string) []domain.ResolvedVideo
	// ExtractTextFromImage extracts text from an image using OCR
	ExtractTextFromImage(imageBase64 string) (string, error)
	CreateLibrary(l *domain.Library) (*domain.Library, error)
	UpdateLibrary(l *domain.Library) error
	DeleteLibrary(l *domain.Library) error
	ListLibraries(ownerId string) ([]domain.Library, error)
	ListItemsByLibrary(ownerId string, libraryId string, continuationToken string, pageSize int) (*domain.LibraryContent, error)
	// ListItemsByLibraryGrouped returns library content with collections nested with their items
	ListItemsByLibraryGrouped(ownerId string, libraryId string, continuationToken string, pageSize int) (*domain.GroupedLibraryContent, error)
	// GetLibraryItem returns a single item, resolving shared-library ownership.
	// Returns an error matching domain.ErrItemNotFound when the item is absent.
	GetLibraryItem(ownerId string, libraryId string, itemId string) (*domain.LibraryItem, error)
	CreateItem(i *domain.LibraryItem) (*domain.LibraryItem, error)
	DeleteItem(i *domain.LibraryItem) error
	UpdateItem(i *domain.LibraryItem, fetchPicture bool) error
	ShareLibrary(sh *domain.ShareLibrary) error
	UnshareLibrary(sh *domain.UnshareLibrary) error
	SearchItems(ownerId string, terms []string) ([]*domain.LibraryItem, error)
	LendItem(ownerId string, libraryId string, itemId string, lendTo string) error
	ReturnItem(ownerId string, libraryId string, itemId string, from string) error
	GetLibraryItemHistory(ownerId string, libraryId string, itemId string, continuationToken string, pageSize int) (*domain.ItemHistory, error)
	DeleteLibraryItemHistory(ownerId string, libraryId string, itemId string) error
	// Collection methods
	CreateCollection(c *domain.Collection) (*domain.Collection, error)
	UpdateCollection(c *domain.Collection) error
	DeleteCollection(c *domain.Collection) error
	GetCollection(ownerId string, libraryId string, collectionId string) (*domain.Collection, error)
	ListCollectionsByLibrary(ownerId string, libraryId string) ([]domain.Collection, error)
}
