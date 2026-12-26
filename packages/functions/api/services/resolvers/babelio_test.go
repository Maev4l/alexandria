package resolvers

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"alexandria.isnan.eu/functions/internal/domain"
)

// The parts of a Babelio book page the resolver reads, copied from a live page. The JSON-LD graph
// keeps its second node because the resolver has to pick the Book out of a mixed list.
const babelioBookPage = `<!DOCTYPE html><html><head>
<link rel="canonical" href="https://www.babelio.com/livres/Goscinny-Asterix-tome-1--Asterix-le-gaulois/17540" />
</head><body>
<h1 class="book-title">Astérix, tome 1 : Astérix le gaulois</h1>
<div class="hero-summary" id="d_bio">Dans le camp fortifié... <button type="button" class="hero-voir-plus" onclick="voir_plus_a('#d_bio',1,1598959);">Voir plus</button></div>
<script type="application/ld+json">
{"@context":"https://schema.org","@graph":[
{"@type":"BreadcrumbList","name":"Fil d'Ariane"},
{"@type":"Book","name":"Ast\u00e9rix, tome 1 : Ast\u00e9rix le gaulois","image":"https:\/\/www.babelio.com\/couv\/CVT_7687.jpg",
"author":[{"@type":"Person","name":"Ren\u00e9 Goscinny"},{"@type":"Person","name":"Albert Uderzo"}],
"description":"Dans le camp fortifi\u00e9...",
"review":[{"@type":"Review","author":{"@type":"Person","name":"Un lecteur"}}]}
]}</script>
</body></html>`

// Babelio redirects an ISBN it does not know to its home page, which describes no book.
const babelioHomePage = `<!DOCTYPE html><html><head><link rel="canonical" href="https://www.babelio.com" /></head>
<body><h1 class="home-hero-title">Découvrez votre prochain livre</h1></body></html>`

// resolveBabelio runs the resolver against a stand-in for Babelio that serves page for the ISBN
// and answers the "Voir plus" request with expandStatus and expandBody.
func resolveBabelio(t *testing.T, page string, expandStatus int, expandBody string) []domain.ResolvedBook {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /isbn/{code}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	mux.HandleFunc("POST /aj_voir_plus_a.php", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("type") != "1" || r.FormValue("id_obj") != "1598959" {
			t.Errorf("unexpected summary request: %v", r.Form)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(expandStatus)
		_, _ = w.Write([]byte(expandBody))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	ch := make(chan []domain.ResolvedBook, 1)
	(&babelioResolver{client: server.Client(), url: server.URL}).Resolve("9782012101333", ch)
	return <-ch
}

func TestBabelioResolvesBookPage(t *testing.T) {
	books := resolveBabelio(t, babelioBookPage, http.StatusOK, "Dans le camp fortifié romain Petibonum.<br>")
	if len(books) != 1 {
		t.Fatalf("got %d books, want 1", len(books))
	}
	b := books[0]
	if b.Error != nil {
		t.Fatalf("unexpected error: %s", *b.Error)
	}
	if b.Id != "Babelio#17540" {
		t.Errorf("id = %q", b.Id)
	}
	if b.Title != "Astérix, tome 1 : Astérix le gaulois" {
		t.Errorf("title = %q", b.Title)
	}
	// Reviewers are Persons too: only the book's own authors may come back.
	if want := []string{"René Goscinny", "Albert Uderzo"}; !slices.Equal(b.Authors, want) {
		t.Errorf("authors = %v, want %v", b.Authors, want)
	}
	if b.PictureUrl == nil || *b.PictureUrl != "https://www.babelio.com/couv/CVT_7687.jpg" {
		t.Errorf("picture = %v", b.PictureUrl)
	}
	if b.Summary != "Dans le camp fortifié romain Petibonum." {
		t.Errorf("summary = %q, want the expanded one", b.Summary)
	}
}

func TestBabelioKeepsShortSummaryWhenExpandFails(t *testing.T) {
	books := resolveBabelio(t, babelioBookPage, http.StatusTooManyRequests, "Too many requests")
	if len(books) != 1 {
		t.Fatalf("got %d books, want 1", len(books))
	}
	if books[0].Summary != "Dans le camp fortifié..." {
		t.Errorf("summary = %q, want the one printed on the page", books[0].Summary)
	}
}

func TestBabelioUnknownIsbnFindsNothing(t *testing.T) {
	if books := resolveBabelio(t, babelioHomePage, http.StatusOK, ""); len(books) != 0 {
		t.Errorf("got %v, want no book", books)
	}
}
