//go:build integration

package storage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/persistence"
	"alexandria.isnan.eu/functions/internal/searchindex"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/blugelabs/bluge"
)

// randomId keeps tests independent: they share one bucket, so each uses its own keys.
func randomId(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random id: %v", err)
	}
	return hex.EncodeToString(b)
}

func rawS3() *s3.Client { return s3.NewFromConfig(emuCfg) }

func putRaw(t *testing.T, bucket, key string, body []byte) {
	t.Helper()
	_, err := rawS3().PutObject(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader(body),
	})
	if err != nil {
		t.Fatalf("raw put %s: %v", key, err)
	}
}

func objectExists(t *testing.T, key string) bool {
	t.Helper()
	out, err := rawS3().ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{
		Bucket: aws.String(bucketName),
		Prefix: aws.String(key),
	})
	if err != nil {
		t.Fatalf("list %s: %v", key, err)
	}
	for _, o := range out.Contents {
		if aws.ToString(o.Key) == key {
			return true
		}
	}
	return false
}

func pictureKey(owner, library, item string) string {
	return "user/" + owner + "/library/" + library + "/item/" + item
}

// PutPicture only stages the upload under incoming/ with the target as metadata; a
// separate resize function later writes the final object. The test plays that function.
func TestPutGetPicture_RoundTrips(t *testing.T) {
	owner, library, item := randomId(t), randomId(t), randomId(t)
	picture := []byte("fake-jpeg-bytes")

	if err := store.PutPicture(owner, library, item, picture); err != nil {
		t.Fatalf("PutPicture: %v", err)
	}

	head, err := rawS3().HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String("incoming/" + item),
	})
	if err != nil {
		t.Fatalf("staged object missing: %v", err)
	}
	// The SDK normalises user metadata keys to lowercase on the way back.
	if got, want := head.Metadata["targetprefix"], pictureKey(owner, library, item); got != want {
		t.Fatalf("TargetPrefix metadata = %q, want %q", got, want)
	}
	if head.Metadata["targetwidth"] != "210" || head.Metadata["targetheight"] != "300" {
		t.Fatalf("unexpected target size metadata: %v", head.Metadata)
	}

	// Simulate the resize function publishing the picture at its final key.
	putRaw(t, bucketName, head.Metadata["targetprefix"], picture)

	got, err := store.GetPicture(owner, library, item)
	if err != nil {
		t.Fatalf("GetPicture: %v", err)
	}
	if !bytes.Equal(got, picture) {
		t.Fatalf("GetPicture = %q, want %q", got, picture)
	}
}

func TestDeletePicture_RemovesOnlyThatPicture(t *testing.T) {
	owner, library := randomId(t), randomId(t)
	keep, drop := randomId(t), randomId(t)
	putRaw(t, bucketName, pictureKey(owner, library, keep), []byte("keep"))
	putRaw(t, bucketName, pictureKey(owner, library, drop), []byte("drop"))

	if err := store.DeletePicture(owner, library, drop); err != nil {
		t.Fatalf("DeletePicture: %v", err)
	}

	if objectExists(t, pictureKey(owner, library, drop)) {
		t.Fatal("deleted picture is still there")
	}
	if !objectExists(t, pictureKey(owner, library, keep)) {
		t.Fatal("sibling picture was deleted")
	}
}

func TestDeletePictures_RemovesEveryPictureOfTheLibraryOnly(t *testing.T) {
	owner := randomId(t)
	libA, libB := randomId(t), randomId(t)
	items := []string{randomId(t), randomId(t), randomId(t)}
	for _, it := range items {
		putRaw(t, bucketName, pictureKey(owner, libA, it), []byte("a"))
	}
	otherItem := randomId(t)
	putRaw(t, bucketName, pictureKey(owner, libB, otherItem), []byte("b"))

	if err := store.DeletePictures(owner, libA); err != nil {
		t.Fatalf("DeletePictures: %v", err)
	}

	for _, it := range items {
		if objectExists(t, pictureKey(owner, libA, it)) {
			t.Fatalf("picture %s of the deleted library survived", it)
		}
	}
	if !objectExists(t, pictureKey(owner, libB, otherItem)) {
		t.Fatal("picture of another library was deleted")
	}
}

// A missing picture is a normal outcome (the item has none), not a failure: the adapter
// reports it as a nil result with no error.
func TestGetPicture_Missing_ReturnsNilWithoutError(t *testing.T) {
	got, err := store.GetPicture(randomId(t), randomId(t), randomId(t))
	if err != nil {
		t.Fatalf("GetPicture on a missing key returned error: %v", err)
	}
	if got != nil {
		t.Fatalf("GetPicture = %q, want nil", got)
	}
}

func TestGetSharedLibraries_ParsesManifest(t *testing.T) {
	manifest := `{"user-1":[{"ownerId":"o1","libraryId":"l1"},{"ownerId":"o2","libraryId":"l2"}],"user-2":[{"ownerId":"o1","libraryId":"l3"}]}`
	putRaw(t, os.Getenv("S3_INDEX_BUCKET"), "indexes/"+os.Getenv("SHARE_LIBRARIES_FILE_NAME"), []byte(manifest))

	got, err := store.GetSharedLibraries()
	if err != nil {
		t.Fatalf("GetSharedLibraries: %v", err)
	}

	want := map[string][]ports.SharedLibraryEntry{
		"user-1": {{OwnerId: "o1", LibraryId: "l1"}, {OwnerId: "o2", LibraryId: "l2"}},
		"user-2": {{OwnerId: "o1", LibraryId: "l3"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, w := range want {
		g := got[k]
		if len(g) != len(w) {
			t.Fatalf("%s: got %v, want %v", k, g, w)
		}
		for i := range w {
			if g[i] != w[i] {
				t.Fatalf("%s[%d]: got %v, want %v", k, i, g[i], w[i])
			}
		}
	}
}

// tarGzDirectory mirrors how the index-items function packs the index, so the adapter is
// tested against the archive layout it receives in production.
func tarGzDirectory(t *testing.T, dir string) []byte {
	t.Helper()
	buf := new(bytes.Buffer)
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, info.Name())
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		header.Name = rel
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(tw, f)
		return err
	})
	if err != nil {
		t.Fatalf("tar index: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestGetBlugeIndex_DownloadsAndUnpacksArchive(t *testing.T) {
	srcDir := t.TempDir()
	writer, err := bluge.OpenWriter(bluge.DefaultConfig(srcDir))
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	item := &persistence.LibraryItem{
		PK:        "owner#O1",
		SK:        "library#L1#item#i1",
		Id:        "i1",
		Title:     "Dune",
		OwnerId:   "O1",
		LibraryId: "L1",
	}
	if err := writer.Update(searchindex.NewDocument(item).ID(), searchindex.NewDocument(item)); err != nil {
		t.Fatalf("index document: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	putRaw(t, os.Getenv("S3_INDEX_BUCKET"), "indexes/"+os.Getenv("GLOBAL_INDEX_FILE_NAME"), tarGzDirectory(t, srcDir))

	indexDir, cleanup, err := store.GetBlugeIndex()
	if err != nil {
		t.Fatalf("GetBlugeIndex: %v", err)
	}
	if indexDir == "" || cleanup == nil {
		t.Fatalf("expected an index, got dir=%q cleanup=%v", indexDir, cleanup != nil)
	}

	reader, err := bluge.OpenReader(bluge.DefaultConfig(indexDir))
	if err != nil {
		cleanup()
		t.Fatalf("open unpacked index: %v", err)
	}
	dmi, err := reader.Search(context.Background(), bluge.NewAllMatches(searchindex.TextQuery([]string{"dune"})))
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	found := 0
	// An iterator error ends the loop with a nil match, so it is checked on every step; a
	// failing iteration must not be mistaken for "no more results".
	for {
		m, err := dmi.Next()
		if err != nil {
			t.Fatalf("iterate: %v", err)
		}
		if m == nil {
			break
		}
		found++
	}
	if found != 1 {
		t.Fatalf("matches = %d, want 1", found)
	}
	_ = reader.Close()

	cleanup()
	if _, err := os.Stat(indexDir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left %s behind (stat err: %v)", indexDir, err)
	}
}
