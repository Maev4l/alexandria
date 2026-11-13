//go:build integration

package main

import (
	"context"
	"os"
	"testing"
	"time"

	storage "alexandria.isnan.eu/functions/api/repositories/s3"
	"alexandria.isnan.eu/functions/internal/emulatortest"
	"alexandria.isnan.eu/functions/internal/identifier"
	"alexandria.isnan.eu/functions/internal/persistence"
	"alexandria.isnan.eu/functions/internal/searchindex"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/blugelabs/bluge"
)

// emuCfg lets tests seed the table directly, independently of the code under test.
var emuCfg aws.Config

// Both are read by the handlers per call from the environment the Makefile exports.
var (
	table  = os.Getenv("DYNAMODB_TABLE_NAME")
	bucket = os.Getenv("S3_INDEX_BUCKET")
)

func TestMain(m *testing.M) {
	// The api storage suite writes the same bucket from another package and `go test` runs
	// packages in parallel: distinct object names keep the two from racing. The handlers
	// read these per call, so setting them here is early enough.
	_ = os.Setenv("GLOBAL_INDEX_FILE_NAME", "index-items-global-index.tar.gz")
	_ = os.Setenv("SHARE_LIBRARIES_FILE_NAME", "index-items-shared-libraries.json")

	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		emuCfg = cfg
		if err := emulatortest.CreateTable(ctx, cfg, table); err != nil {
			return err
		}
		return emulatortest.CreateBucket(ctx, cfg, bucket)
	}))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// streamImage converts a persisted record into the image a DynamoDB stream would carry.
// Stream records are built by hand because the design does not rely on the emulator's
// stream or Lambda wiring.
func streamImage(t *testing.T, record any) map[string]events.DynamoDBAttributeValue {
	t.Helper()
	item, err := attributevalue.MarshalMap(record)
	must(t, err)
	image := make(map[string]events.DynamoDBAttributeValue, len(item))
	for k, v := range item {
		image[k] = streamValue(t, v)
	}
	return image
}

func streamValue(t *testing.T, v types.AttributeValue) events.DynamoDBAttributeValue {
	t.Helper()
	switch x := v.(type) {
	case *types.AttributeValueMemberS:
		return events.NewStringAttribute(x.Value)
	case *types.AttributeValueMemberN:
		return events.NewNumberAttribute(x.Value)
	case *types.AttributeValueMemberBOOL:
		return events.NewBooleanAttribute(x.Value)
	case *types.AttributeValueMemberNULL:
		return events.NewNullAttribute()
	case *types.AttributeValueMemberL:
		list := make([]events.DynamoDBAttributeValue, 0, len(x.Value))
		for _, e := range x.Value {
			list = append(list, streamValue(t, e))
		}
		return events.NewListAttribute(list)
	default:
		t.Fatalf("unsupported attribute type %T in a stream image", v)
		return events.DynamoDBAttributeValue{}
	}
}

func streamEvent(t *testing.T, name string, oldRecord, newRecord any) events.DynamoDBEvent {
	t.Helper()
	change := events.DynamoDBStreamRecord{}
	if oldRecord != nil {
		change.OldImage = streamImage(t, oldRecord)
	}
	if newRecord != nil {
		change.NewImage = streamImage(t, newRecord)
	}
	return events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{{EventName: name, Change: change}}}
}

func newItem(title string) persistence.LibraryItem {
	owner, library, id := identifier.NewId(), identifier.NewId(), identifier.NewId()
	now := time.Now().UTC()
	return persistence.LibraryItem{
		PK: persistence.MakeLibraryItemPK(owner),
		SK: persistence.MakeLibraryItemSK(library, id),
		// The table's secondary indexes reject empty keys, which matters for the rows the
		// resync test writes straight into the table.
		GSI1PK:     persistence.MakeLibraryItemGSI1PK(owner, library),
		GSI1SK:     persistence.MakeLibraryItemGSI1SK(title, nil, nil),
		GSI2PK:     persistence.MakeLibraryItemGSI2PK(owner),
		GSI2SK:     persistence.MakeLibraryItemGSI2SK(title),
		Id:         id,
		Title:      title,
		OwnerId:    owner,
		LibraryId:  library,
		UpdatedAt:  &now,
		EntityType: persistence.TypeBook,
	}
}

func newShare() persistence.SharedLibrary {
	owner, library := identifier.NewId(), identifier.NewId()
	now := time.Now().UTC()
	return persistence.SharedLibrary{
		PK:           persistence.MakeSharedLibraryPK(owner),
		SK:           persistence.MakeSharedLibrarySK(library),
		LibraryId:    library,
		SharedToId:   identifier.NewId(),
		SharedFromId: owner,
		UpdatedAt:    &now,
		EntityType:   persistence.TypeSharedLibrary,
	}
}

// searchIds opens the archived index through the same adapter the API uses and returns the
// document ids matching the terms.
func searchIds(t *testing.T, terms ...string) map[string]bool {
	t.Helper()
	dir, cleanup, err := storage.NewObjectStorage(emulatortest.Region).GetBlugeIndex()
	must(t, err)
	if dir == "" {
		t.Fatal("no index was archived")
	}
	defer cleanup()

	reader, err := bluge.OpenReader(bluge.DefaultConfig(dir))
	must(t, err)
	defer func() { _ = reader.Close() }()

	dmi, err := reader.Search(context.Background(), bluge.NewAllMatches(searchindex.TextQuery(terms)))
	must(t, err)
	ids := map[string]bool{}
	// An iterator error ends the loop with a nil match, so it is checked on every step: otherwise
	// a failing iteration would look like "no more results" and silently shrink the id set.
	for {
		match, err := dmi.Next()
		must(t, err)
		if match == nil {
			break
		}
		must(t, match.VisitStoredFields(func(field string, value []byte) bool {
			if field == "_id" {
				ids[string(value)] = true
			}
			return true
		}))
	}
	return ids
}

func TestStreamInsert_MakesTheItemSearchable(t *testing.T) {
	// A unique token keeps the assertion independent of whatever else sits in the index.
	token := "zz" + identifier.NewId()[:8]
	item := newItem("L'Étranger " + token)

	must(t, streamHandler(streamEvent(t, "INSERT", nil, item)))

	if !searchIds(t, "etranger", token)[searchindex.DocumentId(&item)] {
		t.Fatal("inserted item is not searchable by its folded title")
	}
}

func TestStreamRemove_DropsTheItemFromTheIndex(t *testing.T) {
	token := "zz" + identifier.NewId()[:8]
	item := newItem("Dune " + token)
	must(t, streamHandler(streamEvent(t, "INSERT", nil, item)))
	if !searchIds(t, token)[searchindex.DocumentId(&item)] {
		t.Fatal("precondition: item must be indexed before removal")
	}

	must(t, streamHandler(streamEvent(t, "REMOVE", item, nil)))

	if searchIds(t, token)[searchindex.DocumentId(&item)] {
		t.Fatal("removed item is still searchable")
	}
}

func TestStreamShare_WritesTheSharedLibrariesManifest(t *testing.T) {
	share := newShare()

	must(t, streamHandler(streamEvent(t, "INSERT", nil, share)))

	got, err := storage.NewObjectStorage(emulatortest.Region).GetSharedLibraries()
	must(t, err)
	for _, e := range got[share.SharedToId] {
		if e.OwnerId == share.SharedFromId && e.LibraryId == share.LibraryId {
			return
		}
	}
	t.Fatalf("manifest for %s = %v, want it to list library %s of %s", share.SharedToId, got[share.SharedToId], share.LibraryId, share.SharedFromId)
}

func TestFullResync_RebuildsFromTheTable(t *testing.T) {
	token := "zz" + identifier.NewId()[:8]
	first, second := newItem("Neuromancer "+token), newItem("Hyperion "+token)
	share := newShare()
	client := dynamodb.NewFromConfig(emuCfg)
	for _, row := range []any{first, second, share} {
		attrs, err := attributevalue.MarshalMap(row)
		must(t, err)
		_, err = client.PutItem(context.Background(), &dynamodb.PutItemInput{TableName: aws.String(table), Item: attrs})
		must(t, err)
	}

	must(t, fullResync())

	ids := searchIds(t, token)
	for _, item := range []persistence.LibraryItem{first, second} {
		if !ids[searchindex.DocumentId(&item)] {
			t.Fatalf("seeded item %q is missing from the rebuilt index", item.Title)
		}
	}
	got, err := storage.NewObjectStorage(emulatortest.Region).GetSharedLibraries()
	must(t, err)
	if len(got[share.SharedToId]) != 1 || got[share.SharedToId][0].LibraryId != share.LibraryId {
		t.Fatalf("rebuilt manifest for %s = %v", share.SharedToId, got[share.SharedToId])
	}
}
