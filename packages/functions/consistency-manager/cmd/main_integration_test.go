//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/internal/emulatortest"
	"alexandria.isnan.eu/functions/internal/identifier"
	"alexandria.isnan.eu/functions/internal/persistence"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// emuCfg lets tests seed and read rows directly, independently of the code under test.
var emuCfg aws.Config

// The handlers read the table name from DYNAMODB_TABLE_NAME at load time; the Makefile
// exports the same value this suite creates the table under.
var table = os.Getenv("DYNAMODB_TABLE_NAME")

func TestMain(m *testing.M) {
	os.Exit(emulatortest.Run(m, func(ctx context.Context, cfg aws.Config) error {
		emuCfg = cfg
		return emulatortest.CreateTable(ctx, cfg, table)
	}))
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
	case *types.AttributeValueMemberSS:
		return events.NewStringSetAttribute(x.Value)
	case *types.AttributeValueMemberL:
		list := make([]events.DynamoDBAttributeValue, 0, len(x.Value))
		for _, e := range x.Value {
			list = append(list, streamValue(t, e))
		}
		return events.NewListAttribute(list)
	case *types.AttributeValueMemberM:
		m := make(map[string]events.DynamoDBAttributeValue, len(x.Value))
		for k, e := range x.Value {
			m[k] = streamValue(t, e)
		}
		return events.NewMapAttribute(m)
	default:
		t.Fatalf("unsupported attribute type %T in a stream image", v)
		return events.DynamoDBAttributeValue{}
	}
}

func record(t *testing.T, name string, oldRecord, newRecord any) events.DynamoDBEventRecord {
	t.Helper()
	change := events.DynamoDBStreamRecord{}
	if oldRecord != nil {
		change.OldImage = streamImage(t, oldRecord)
	}
	if newRecord != nil {
		change.NewImage = streamImage(t, newRecord)
	}
	return events.DynamoDBEventRecord{EventName: name, Change: change}
}

func put(t *testing.T, record any) {
	t.Helper()
	item, err := attributevalue.MarshalMap(record)
	must(t, err)
	_, err = dynamodb.NewFromConfig(emuCfg).PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: aws.String(table),
		Item:      item,
	})
	must(t, err)
}

// rawItem reads a row straight from DynamoDB, so assertions never pass through the code
// under test.
func rawItem(t *testing.T, pk, sk string) map[string]types.AttributeValue {
	t.Helper()
	out, err := dynamodb.NewFromConfig(emuCfg).GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName:      aws.String(table),
		Key:            map[string]types.AttributeValue{"PK": &types.AttributeValueMemberS{Value: pk}, "SK": &types.AttributeValueMemberS{Value: sk}},
		ConsistentRead: aws.Bool(true),
	})
	must(t, err)
	if len(out.Item) == 0 {
		t.Fatalf("row %s / %s must exist", pk, sk)
	}
	return out.Item
}

func str(t *testing.T, item map[string]types.AttributeValue, attribute string) string {
	t.Helper()
	v, ok := item[attribute].(*types.AttributeValueMemberS)
	if !ok {
		t.Fatalf("attribute %s should be a string, got %T", attribute, item[attribute])
	}
	return v.Value
}

// requireCleared accepts a NULL or an absent attribute: both mean "no value" to every
// reader of the table.
func requireCleared(t *testing.T, item map[string]types.AttributeValue, attribute string) {
	t.Helper()
	v, present := item[attribute]
	if !present {
		return
	}
	_, isNull := v.(*types.AttributeValueMemberNULL)
	if !isNull {
		t.Fatalf("attribute %s should be cleared, got %T", attribute, v)
	}
}

// requirePartiQLBatch turns a missing BatchExecuteStatement into a visible skip. The
// handlers log and swallow errors, so without this probe an unsupported operation would
// look like "nothing changed" and pass or fail for the wrong reason.
func requirePartiQLBatch(t *testing.T) {
	t.Helper()
	_, err := dynamodb.NewFromConfig(emuCfg).BatchExecuteStatement(context.Background(), &dynamodb.BatchExecuteStatementInput{
		Statements: []types.BatchStatementRequest{{
			Statement: aws.String(fmt.Sprintf(`UPDATE "%s" SET LibraryName=? WHERE PK=? AND SK=?`, table)),
			Parameters: []types.AttributeValue{
				&types.AttributeValueMemberS{Value: "probe"},
				&types.AttributeValueMemberS{Value: "owner#probe-" + identifier.NewId()},
				&types.AttributeValueMemberS{Value: "library#probe"},
			},
		}},
	})
	emulatortest.SkipIfUnsupported(t, err, "dynamodb:BatchExecuteStatement")
}

type fixture struct {
	owner, library string
}

func newFixture() fixture {
	return fixture{owner: identifier.NewId(), library: identifier.NewId()}
}

func (f fixture) item(title, libraryName string, collection *persistence.Collection, order *int) persistence.LibraryItem {
	id := identifier.NewId()
	now := time.Now().UTC()
	item := persistence.LibraryItem{
		PK:          persistence.MakeLibraryItemPK(f.owner),
		SK:          persistence.MakeLibraryItemSK(f.library, id),
		GSI1PK:      persistence.MakeLibraryItemGSI1PK(f.owner, f.library),
		GSI2PK:      persistence.MakeLibraryItemGSI2PK(f.owner),
		GSI2SK:      persistence.MakeLibraryItemGSI2SK(title),
		Id:          id,
		Title:       title,
		OwnerId:     f.owner,
		LibraryId:   f.library,
		LibraryName: libraryName,
		UpdatedAt:   &now,
		EntityType:  persistence.TypeBook,
		Order:       order,
	}
	var collectionName *string
	if collection != nil {
		collectionName = &collection.Name
		item.CollectionId = &collection.Id
		item.CollectionName = &collection.Name
	}
	item.GSI1SK = persistence.MakeLibraryItemGSI1SK(title, collectionName, order)
	return item
}

func (f fixture) collection(name string) persistence.Collection {
	id := identifier.NewId()
	return persistence.Collection{
		PK:         persistence.MakeCollectionPK(f.owner),
		SK:         persistence.MakeCollectionSK(f.library, id),
		GSI1PK:     persistence.MakeCollectionGSI1PK(f.owner, f.library),
		GSI1SK:     persistence.MakeCollectionGSI1SK(name),
		Id:         id,
		Name:       name,
		OwnerId:    f.owner,
		LibraryId:  f.library,
		EntityType: persistence.TypeCollection,
	}
}

func (f fixture) libraryRecord(name string) persistence.Library {
	return persistence.Library{
		PK:         persistence.MakeLibraryPK(f.owner),
		SK:         persistence.MakeLibrarySK(f.library),
		GSI1PK:     persistence.MakeLibraryGSI1PK(f.owner),
		GSI1SK:     persistence.MakeLibraryGSI1SK(name),
		Id:         f.library,
		Name:       name,
		OwnerId:    f.owner,
		EntityType: persistence.TypeLibrary,
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal(t *testing.T, want, got string, context ...string) {
	t.Helper()
	if want != got {
		t.Fatalf("%v: want %q, got %q", context, want, got)
	}
}

func intPtr(i int) *int { return &i }

func TestLibraryRename_PropagatesToEveryItem(t *testing.T) {
	requirePartiQLBatch(t)
	f := newFixture()
	oldLib, newLib := f.libraryRecord("Old shelf"), f.libraryRecord("New shelf")
	coll := f.collection("Saga")

	// A collection member and a plain item: the rename must reach both.
	plain := f.item("Plain", oldLib.Name, nil, nil)
	member := f.item("Member", oldLib.Name, &coll, intPtr(1))
	// An item of another library of the same owner must stay untouched.
	other := newFixture()
	other.owner = f.owner
	foreign := other.item("Foreign", "Elsewhere", nil, nil)
	for _, r := range []any{newLib, plain, member, foreign} {
		put(t, r)
	}

	must(t, handler(events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{record(t, "MODIFY", oldLib, newLib)}}))

	for _, it := range []persistence.LibraryItem{plain, member} {
		got := rawItem(t, it.PK, it.SK)
		equal(t, "New shelf", str(t, got, "LibraryName"), it.Title)
		// Only LibraryName is the handler's business; ordering keys stay as they were.
		equal(t, it.GSI1SK, str(t, got, "GSI1SK"), it.Title)
	}
	equal(t, "Elsewhere", str(t, rawItem(t, foreign.PK, foreign.SK), "LibraryName"))
}

func TestCollectionRename_PropagatesToItsItems(t *testing.T) {
	requirePartiQLBatch(t)
	f := newFixture()
	oldColl := f.collection("Old saga")
	newColl := oldColl
	newColl.Name = "New saga"
	newColl.GSI1SK = persistence.MakeCollectionGSI1SK(newColl.Name)

	first := f.item("First", "Shelf", &oldColl, intPtr(1))
	second := f.item("Second", "Shelf", &oldColl, intPtr(2))
	otherColl := f.collection("Other saga")
	bystander := f.item("Bystander", "Shelf", &otherColl, intPtr(1))
	for _, r := range []any{newColl, first, second, bystander} {
		put(t, r)
	}

	must(t, handler(events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{record(t, "MODIFY", oldColl, newColl)}}))

	for _, it := range []persistence.LibraryItem{first, second} {
		got := rawItem(t, it.PK, it.SK)
		equal(t, "New saga", str(t, got, "CollectionName"), it.Title)
		equal(t, persistence.MakeLibraryItemGSI1SK(it.Title, &newColl.Name, it.Order), str(t, got, "GSI1SK"), it.Title)
	}
	got := rawItem(t, bystander.PK, bystander.SK)
	equal(t, "Other saga", str(t, got, "CollectionName"))
	equal(t, bystander.GSI1SK, str(t, got, "GSI1SK"))
}

func TestCollectionDelete_DetachesItsItems(t *testing.T) {
	requirePartiQLBatch(t)
	f := newFixture()
	coll := f.collection("Doomed saga")
	member := f.item("Member", "Shelf", &coll, intPtr(3))
	otherColl := f.collection("Surviving saga")
	bystander := f.item("Bystander", "Shelf", &otherColl, intPtr(1))
	for _, r := range []any{member, bystander} {
		put(t, r)
	}

	must(t, handler(events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{record(t, "REMOVE", coll, nil)}}))

	got := rawItem(t, member.PK, member.SK)
	for _, attribute := range []string{"CollectionId", "CollectionName", "Order"} {
		requireCleared(t, got, attribute)
	}
	// Without a collection the sort key falls back to the title-only form.
	equal(t, persistence.MakeLibraryItemGSI1SK("Member", nil, nil), str(t, got, "GSI1SK"))
	// The rest of the row is not the handler's to touch.
	equal(t, "Member", str(t, got, "Title"))
	equal(t, "Shelf", str(t, got, "LibraryName"))

	kept := rawItem(t, bystander.PK, bystander.SK)
	equal(t, otherColl.Id, str(t, kept, "CollectionId"))
	equal(t, bystander.GSI1SK, str(t, kept, "GSI1SK"))
}

func TestUnknownEntityType_ChangesNothing(t *testing.T) {
	requirePartiQLBatch(t)
	f := newFixture()
	lib := f.libraryRecord("Shelf")
	coll := f.collection("Saga")
	member := f.item("Member", lib.Name, &coll, intPtr(1))
	put(t, member)

	renamed := member
	renamed.Title = "Renamed"
	renamedLib := lib
	renamedLib.Name = "Renamed shelf"

	must(t, handler(events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{
		// A book is not an entity the manager reacts to.
		record(t, "MODIFY", member, renamed),
		// Library renames are only handled on MODIFY.
		record(t, "INSERT", nil, renamedLib),
		// Nor are removals of anything but collections.
		record(t, "REMOVE", lib, nil),
	}}))

	got := rawItem(t, member.PK, member.SK)
	equal(t, "Shelf", str(t, got, "LibraryName"))
	equal(t, coll.Id, str(t, got, "CollectionId"))
	equal(t, member.GSI1SK, str(t, got, "GSI1SK"))
}
