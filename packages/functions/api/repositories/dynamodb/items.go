package dynamodb

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"alexandria.isnan.eu/functions/internal/domain"
	"alexandria.isnan.eu/functions/internal/persistence"
	"alexandria.isnan.eu/functions/internal/slices"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/rs/zerolog/log"
)

func (d *dynamo) DeleteItemEvents(item *domain.LibraryItem) error {
	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		IndexName:              aws.String("GSI1"),
		KeyConditionExpression: aws.String("#GSI1PK = :gsi1pk and begins_with(#GSI1SK,:library_item_history_prefix)"),
		ExpressionAttributeNames: map[string]string{
			"#GSI1PK": "GSI1PK",
			"#GSI1SK": "GSI1SK",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":gsi1pk": &types.AttributeValueMemberS{
				Value: persistence.MakeItemEventGSI1PK(item.OwnerId, item.LibraryId, item.Id),
			},
			":library_item_history_prefix": &types.AttributeValueMemberS{
				Value: "event#",
			},
		},
		ScanIndexForward: aws.Bool(false),
		Limit:            aws.Int32(int32(25)),
	}

	type Record struct {
		PK string `dynamodbav:"PK"`
		SK string `dynamodbav:"SK"`
	}

	records := []types.WriteRequest{}
	queryPaginator := dynamodb.NewQueryPaginator(d.client, &query)

	for i := 0; queryPaginator.HasMorePages(); i++ {
		result, err := queryPaginator.NextPage(context.TODO())

		if err != nil {
			log.Error().Str("id", item.Id).Msgf("Failed to query records to delete: %s", err.Error())
			return err
		}

		if result.Count > 0 {
			for _, item := range result.Items {
				record := Record{}
				if err := attributevalue.UnmarshalMap(item, &record); err != nil {
					log.Warn().Msgf("Failed to unmarshal record: %s", err.Error())
					continue
				}

				records = append(records, types.WriteRequest{
					DeleteRequest: &types.DeleteRequest{
						Key: map[string]types.AttributeValue{
							"PK": &types.AttributeValueMemberS{Value: record.PK},
							"SK": &types.AttributeValueMemberS{Value: record.SK},
						},
					},
				})
			}
		}
	}

	chunks := slices.ChunkBy(records, 25)
	for _, c := range chunks {
		_, err := d.client.BatchWriteItem(context.TODO(), &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{
				tableName: c,
			},
		})
		if err != nil {
			log.Warn().Str("id", item.Id).Msgf("Failed to batch delete records: %s", err.Error())
			continue
		}
	}

	return nil
}

func (d *dynamo) QueryItemEvents(i *domain.LibraryItem, continuationToken string, pageSize int) (*domain.ItemHistory, error) {

	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		IndexName:              aws.String("GSI1"),
		KeyConditionExpression: aws.String("#GSI1PK = :gsi1pk and begins_with(#GSI1SK,:library_item_history_prefix)"),
		ExpressionAttributeNames: map[string]string{
			"#GSI1PK": "GSI1PK",
			"#GSI1SK": "GSI1SK",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":gsi1pk": &types.AttributeValueMemberS{
				Value: persistence.MakeItemEventGSI1PK(i.OwnerId, i.LibraryId, i.Id),
			},
			":library_item_history_prefix": &types.AttributeValueMemberS{
				Value: "event#",
			},
		},
		ScanIndexForward: aws.Bool(false),
		Limit:            aws.Int32(int32(pageSize)),
	}

	if continuationToken != "" {
		lek, err := deserializeLek(continuationToken)
		if err != nil {
			log.Error().Str("id", i.Id).Msg("Unable to deserialize continuation token")
			return nil, errors.New("unable to deserialize continuation token")
		}

		query.ExclusiveStartKey = lek
	}

	result, err := d.client.Query(context.TODO(), &query)
	if err != nil {
		log.Error().Str("id", i.Id).Msgf("Failed to query item history: %s", err.Error())
		return nil, err
	}

	entries := []domain.ItemEvent{}
	for _, item := range result.Items {

		record := persistence.ItemEvent{}
		if err := attributevalue.UnmarshalMap(item, &record); err != nil {
			log.Warn().Str("id", i.Id).Msgf("Failed to unmarshal history entry: %s", err.Error())
		}

		entries = append(entries, domain.ItemEvent{
			Date:  record.UpdatedAt,
			Type:  domain.ItemEventType(record.Type),
			Event: record.Event,
		})
	}

	history := &domain.ItemHistory{
		Entries: entries,
	}

	if result.LastEvaluatedKey != nil {
		nextToken, err := serializeLek(result.LastEvaluatedKey)
		if err != nil {
			log.Error().Str("id", i.Id).Msg("Unable to serialize continuation token")
			return nil, errors.New("unable to serialize continuation token")
		}
		history.ContinuationToken = *nextToken
	}

	return history, nil

}

func (d *dynamo) PutItemEvent(i *domain.LibraryItem, evtType domain.ItemEventType, evt string, date *time.Time) error {

	record := persistence.ItemEvent{
		PK:         persistence.MakeItemEventPK(i.OwnerId),
		SK:         persistence.MakeItemEventSK(i.LibraryId, i.Id, *date),
		GSI1PK:     persistence.MakeItemEventGSI1PK(i.OwnerId, i.LibraryId, i.Id),
		GSI1SK:     persistence.MakeItemEventGSI1SK(*date),
		Type:       string(evtType),
		Event:      evt,
		UpdatedAt:  date,
		EntityType: persistence.TypeEvent,
	}
	item, err := attributevalue.MarshalMap(record)
	if err != nil {
		log.Error().Str("id", i.Id).Msgf("Failed to marshal item event: %s", err.Error())
		return err
	}

	var updReq types.Update
	if evtType == domain.Lent {
		updReq = types.Update{
			TableName: aws.String(tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemPK(i.OwnerId)},
				"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemSK(i.LibraryId, i.Id)},
			},
			UpdateExpression: aws.String("SET LentTo = :person"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":person": &types.AttributeValueMemberS{
					Value: evt,
				},
			},
		}
	}

	if evtType == domain.Returned {
		updReq = types.Update{
			TableName: aws.String(tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemPK(i.OwnerId)},
				"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemSK(i.LibraryId, i.Id)},
			},
			UpdateExpression: aws.String("SET LentTo = :person"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":person": &types.AttributeValueMemberNULL{
					Value: true,
				},
			},
		}
	}

	_, err = d.client.TransactWriteItems(context.TODO(), &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{
				Put: &types.Put{
					TableName: aws.String(tableName),
					Item:      item,
				},
			},
			{
				Update: &updReq,
			},
		},
	})

	if err != nil {
		return err
	}

	return nil
}

func (d *dynamo) GetLibraryItem(ownerId string, libraryId string, itemId string) (*domain.LibraryItem, error) {
	output, err := d.client.GetItem(context.TODO(), &dynamodb.GetItemInput{
		TableName: aws.String(tableName),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemPK(ownerId)},
			"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemSK(libraryId, itemId)},
		},
	})
	if err != nil {
		log.Error().Str("id", itemId).Msgf("Unable to get item: %s", err.Error())
		return nil, errors.New("unable to get item")
	}

	if output.Item == nil {
		// Not a fault: callers decide what a missing item means (e.g. a 404).
		log.Info().Str("id", itemId).Msgf("Item %s does not exist for owner %s", libraryId, ownerId)
		return nil, domain.ErrItemNotFound
	}

	record := persistence.LibraryItem{}
	if err := attributevalue.UnmarshalMap(output.Item, &record); err != nil {
		log.Error().Msgf("Failed to unmarshal item: %s", err.Error())
		return nil, err
	}

	return &domain.LibraryItem{
			Id:             record.Id,
			Title:          record.Title,
			LibraryId:      record.LibraryId,
			LibraryName:    record.LibraryName,
			OwnerName:      record.OwnerName,
			OwnerId:        record.OwnerId,
			UpdatedAt:      record.UpdatedAt,
			Summary:        record.Summary,
			Authors:        record.Authors,
			Isbn:           record.Isbn,
			Type:           domain.ItemType(record.Type),
			PictureUrl:     record.PictureUrl,
			LentTo:         record.LentTo,
			CollectionId:   record.CollectionId,
			CollectionName: record.CollectionName,
			Order:          record.Order,
			// Video-specific fields
			Directors:   record.Directors,
			Cast:        record.Cast,
			ReleaseYear: record.ReleaseYear,
			Duration:    record.Duration,
			TmdbId:      record.TmdbId,
		},
		nil

}

func (d *dynamo) GetMatchedItems(matchedKeys []domain.IndexItem) ([]*domain.LibraryItem, error) {
	var keys []map[string]types.AttributeValue
	for _, v := range matchedKeys {
		keys = append(keys, map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: v.PK},
			"SK": &types.AttributeValueMemberS{Value: v.SK},
		})
	}

	result := []*domain.LibraryItem{}
	if len(keys) > 0 {
		fetch := func(batch []map[string]types.AttributeValue) ([]map[string]types.AttributeValue, []map[string]types.AttributeValue, error) {
			res, err := d.client.BatchGetItem(context.TODO(), &dynamodb.BatchGetItemInput{
				RequestItems: map[string]types.KeysAndAttributes{
					tableName: {Keys: batch},
				},
			})
			if err != nil {
				return nil, nil, err
			}

			var unprocessed []map[string]types.AttributeValue
			if pending, ok := res.UnprocessedKeys[tableName]; ok {
				unprocessed = pending.Keys
			}

			return res.Responses[tableName], unprocessed, nil
		}

		records, err := fetchKeysInBatches(keys, fetch)
		if err != nil {
			log.Error().Msgf("Failed to fetch matched items: %s", err.Error())
			return nil, err
		}

		// The caller hands its keys over ranked by relevance, and BatchGetItem
		// answers in no particular order, so the ranking has to be reapplied.
		for _, v2 := range orderRecordsByKeys(records, keys) {
			record := persistence.LibraryItem{}
			if err := attributevalue.UnmarshalMap(v2, &record); err != nil {
				log.Warn().Msgf("Failed to unmarshal matched library item: %s", err.Error())
				continue
			}

			result = append(result, &domain.LibraryItem{
				Id:             record.Id,
				Title:          record.Title,
				OwnerId:        record.OwnerId,
				OwnerName:      record.OwnerName,
				LibraryId:      record.LibraryId,
				LibraryName:    record.LibraryName,
				Summary:        record.Summary,
				Authors:        record.Authors,
				Isbn:           record.Isbn,
				UpdatedAt:      record.UpdatedAt,
				Type:           domain.ItemType(record.Type),
				PictureUrl:     record.PictureUrl,
				LentTo:         record.LentTo,
				CollectionId:   record.CollectionId,
				CollectionName: record.CollectionName,
				Order:          record.Order,
				// Video-specific fields
				Directors:   record.Directors,
				Cast:        record.Cast,
				ReleaseYear: record.ReleaseYear,
				Duration:    record.Duration,
				TmdbId:      record.TmdbId,
			})
		}
	}

	return result, nil
}

func (d *dynamo) DeleteLibraryItem(i *domain.LibraryItem) error {

	// Get all events for this item with PK=owner#<owner id> and SK begins with library#<library id>#item#<item id>#event
	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		KeyConditionExpression: aws.String("#PK = :ownerId and begins_with(#SK,:library_item_sorting_key)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":ownerId": &types.AttributeValueMemberS{
				Value: persistence.MakeItemEventPK(i.OwnerId),
			},
			":library_item_sorting_key": &types.AttributeValueMemberS{
				Value: fmt.Sprintf("library#%s#item#%s#event", i.LibraryId, i.Id),
			},
		},
		ExpressionAttributeNames: map[string]string{
			"#PK": "PK",
			"#SK": "SK",
		},
		Limit: aws.Int32(25),
	}

	type Record struct {
		PK string `dynamodbav:"PK"`
		SK string `dynamodbav:"SK"`
	}

	records := []types.WriteRequest{}
	queryPaginator := dynamodb.NewQueryPaginator(d.client, &query)
	for j := 0; queryPaginator.HasMorePages(); j++ {
		result, err := queryPaginator.NextPage(context.TODO())

		if err != nil {
			log.Error().Str("id", i.Id).Msgf("Failed to query records to delete: %s", err.Error())
			return err
		}

		if result.Count > 0 {
			for _, item := range result.Items {
				record := Record{}
				if err := attributevalue.UnmarshalMap(item, &record); err != nil {
					log.Warn().Msgf("Failed to unmarshal record: %s", err.Error())
					continue
				}

				records = append(records, types.WriteRequest{
					DeleteRequest: &types.DeleteRequest{
						Key: map[string]types.AttributeValue{
							"PK": &types.AttributeValueMemberS{Value: record.PK},
							"SK": &types.AttributeValueMemberS{Value: record.SK},
						},
					},
				})
			}
		}
	}

	chunks := slices.ChunkBy(records, 25)

	for _, c := range chunks {
		_, err := d.client.BatchWriteItem(context.TODO(), &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{
				tableName: c,
			},
		})
		if err != nil {
			log.Warn().Str("id", i.Id).Msgf("Failed to batch delete records: %s", err.Error())
			continue
		}
	}

	_, err := d.client.TransactWriteItems(context.TODO(), &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			// Remove the library item
			{
				Delete: &types.Delete{
					TableName: aws.String(tableName),
					Key: map[string]types.AttributeValue{
						"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemPK(i.OwnerId)},
						"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemSK(i.LibraryId, i.Id)},
					},
					ConditionExpression: aws.String("attribute_exists(PK) and attribute_exists(SK)"),
				},
			},
			// Decrement TotalItems attribute of the library by 1
			{
				Update: &types.Update{
					TableName: aws.String(tableName),
					Key: map[string]types.AttributeValue{
						"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryPK(i.OwnerId)},
						"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibrarySK(i.LibraryId)},
					},
					UpdateExpression: aws.String("SET TotalItems = TotalItems - :decr"),
					ExpressionAttributeValues: map[string]types.AttributeValue{
						":decr": &types.AttributeValueMemberN{
							Value: "1",
						},
					},
				},
			},
		},
	})

	if err != nil {
		if conditionFailed(err) {
			return domain.ErrItemNotFound
		}
		log.Error().Str("id", i.Id).Msgf("Failed to delete item: %s", err.Error())
		return err
	}

	return nil
}

func (d *dynamo) UpdateLibraryItem(i *domain.LibraryItem) error {

	upd := expression.Set(expression.Name("Title"), expression.Value(i.Title)).
		Set(expression.Name("Summary"), expression.Value(i.Summary)).
		Set(expression.Name("Authors"), expression.Value(i.Authors)).
		Set(expression.Name("Isbn"), expression.Value(i.Isbn)).
		Set(expression.Name("UpdatedAt"), expression.Value(i.UpdatedAt)).
		Set(expression.Name("GSI1SK"), expression.Value(persistence.MakeLibraryItemGSI1SK(i.Title, i.CollectionName, i.Order))).
		Set(expression.Name("GSI2SK"), expression.Value(persistence.MakeLibraryItemGSI2SK(i.Title))).
		Set(expression.Name("PictureUrl"), expression.Value(i.PictureUrl)).
		Set(expression.Name("CollectionId"), expression.Value(i.CollectionId)).
		Set(expression.Name("CollectionName"), expression.Value(i.CollectionName)).
		Set(expression.Name("Order"), expression.Value(i.Order)).
		// Video-specific fields
		Set(expression.Name("Directors"), expression.Value(i.Directors)).
		Set(expression.Name("Cast"), expression.Value(i.Cast)).
		Set(expression.Name("ReleaseYear"), expression.Value(i.ReleaseYear)).
		Set(expression.Name("Duration"), expression.Value(i.Duration)).
		Set(expression.Name("TmdbId"), expression.Value(i.TmdbId))

	expr, _ := expression.NewBuilder().WithUpdate(upd).Build()

	_, err := d.client.UpdateItem(context.TODO(), &dynamodb.UpdateItemInput{
		TableName: aws.String(tableName),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemPK(i.OwnerId)},
			"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryItemSK(i.LibraryId, i.Id)},
		},

		ConditionExpression:       aws.String("attribute_exists(PK) and attribute_exists(SK)"),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		UpdateExpression:          expr.Update(),
	})

	if err != nil {
		// Without the condition an update would silently create a partial item.
		if conditionFailed(err) {
			return domain.ErrItemNotFound
		}
		return err
	}

	return nil
}

func (d *dynamo) PutLibraryItem(i *domain.LibraryItem) error {
	// Determine entity type based on item type
	entityType := persistence.TypeBook
	if i.Type == domain.ItemVideo {
		entityType = persistence.TypeVideo
	}

	record := persistence.LibraryItem{
		PK:             persistence.MakeLibraryItemPK(i.OwnerId),
		SK:             persistence.MakeLibraryItemSK(i.LibraryId, i.Id),
		GSI1PK:         persistence.MakeLibraryItemGSI1PK(i.OwnerId, i.LibraryId),
		GSI1SK:         persistence.MakeLibraryItemGSI1SK(i.Title, i.CollectionName, i.Order),
		GSI2PK:         persistence.MakeLibraryItemGSI2PK(i.OwnerId),
		GSI2SK:         persistence.MakeLibraryItemGSI2SK(i.Title),
		Id:             i.Id,
		OwnerName:      i.OwnerName,
		OwnerId:        i.OwnerId,
		Title:          i.Title,
		Summary:        i.Summary,
		UpdatedAt:      i.UpdatedAt,
		LibraryId:      i.LibraryId,
		LibraryName:    i.LibraryName,
		Authors:        i.Authors,
		Isbn:           i.Isbn,
		Type:           int(i.Type),
		PictureUrl:     i.PictureUrl,
		EntityType:     entityType,
		CollectionId:   i.CollectionId,
		CollectionName: i.CollectionName,
		Order:          i.Order,
		// Video-specific fields
		Directors:   i.Directors,
		Cast:        i.Cast,
		ReleaseYear: i.ReleaseYear,
		Duration:    i.Duration,
		TmdbId:      i.TmdbId,
	}

	item, err := attributevalue.MarshalMap(record)
	if err != nil {
		log.Error().Str("title", i.Title).Msgf("Failed to marshal item: %s", err.Error())
		return err
	}

	_, err = d.client.TransactWriteItems(context.TODO(), &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			// Insert the library item
			{
				Put: &types.Put{
					TableName: aws.String(tableName),
					Item:      item,
				},
			},
			// Increment TotalItems attribute of the library by 1
			{
				Update: &types.Update{
					TableName: aws.String(tableName),
					Key: map[string]types.AttributeValue{
						"PK": &types.AttributeValueMemberS{Value: persistence.MakeLibraryPK(i.OwnerId)},
						"SK": &types.AttributeValueMemberS{Value: persistence.MakeLibrarySK(i.LibraryId)},
					},
					UpdateExpression: aws.String("SET TotalItems = TotalItems + :incr"),
					ExpressionAttributeValues: map[string]types.AttributeValue{
						":incr": &types.AttributeValueMemberN{
							Value: "1",
						},
					},
				},
			},
		},
	})

	if err != nil {
		log.Error().Str("title", i.Title).Msgf("Failed to put item: %s", err.Error())
		return err
	}

	return nil
}

func (d *dynamo) QueryItemsByLibrary(ownerId string, libraryId string, continuationToken string, pageSize int) (*domain.LibraryContent, error) {
	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		IndexName:              aws.String("GSI1"),
		KeyConditionExpression: aws.String("#GSI1PK = :gsi1pk and begins_with(#GSI1SK,:library_item_prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":gsi1pk": &types.AttributeValueMemberS{
				Value: persistence.MakeLibraryItemGSI1PK(ownerId, libraryId),
			},
			":library_item_prefix": &types.AttributeValueMemberS{
				Value: "item#",
			},
		},
		ExpressionAttributeNames: map[string]string{
			"#GSI1PK": "GSI1PK",
			"#GSI1SK": "GSI1SK",
		},
		Limit: aws.Int32(int32(pageSize)),
	}

	if continuationToken != "" {
		lek, err := deserializeLek(continuationToken)
		if err != nil {
			log.Error().Str("id", libraryId).Msgf("Unable to deserialize continuation token: %s", err.Error())
			return nil, errors.New("unable to deserialize continuation token")
		}

		query.ExclusiveStartKey = lek
	}

	result, err := d.client.Query(context.TODO(), &query)
	if err != nil {
		log.Error().Str("id", libraryId).Msgf("Failed to query library items: %s", err.Error())
		return nil, err
	}

	items := []*domain.LibraryItem{}
	for _, item := range result.Items {

		record := persistence.LibraryItem{}
		if err := attributevalue.UnmarshalMap(item, &record); err != nil {
			log.Warn().Str("id", libraryId).Msgf("Failed to unmarshal library item: %s", err.Error())
		}

		items = append(items, &domain.LibraryItem{
			Id:             record.Id,
			Title:          record.Title,
			OwnerId:        record.OwnerId,
			OwnerName:      record.OwnerName,
			LibraryId:      record.LibraryId,
			LibraryName:    record.LibraryName,
			Summary:        record.Summary,
			Authors:        record.Authors,
			Isbn:           record.Isbn,
			UpdatedAt:      record.UpdatedAt,
			Type:           domain.ItemType(record.Type),
			PictureUrl:     record.PictureUrl,
			LentTo:         record.LentTo,
			CollectionId:   record.CollectionId,
			CollectionName: record.CollectionName,
			Order:          record.Order,
			// Video-specific fields
			Directors:   record.Directors,
			Cast:        record.Cast,
			ReleaseYear: record.ReleaseYear,
			Duration:    record.Duration,
			TmdbId:      record.TmdbId,
		})
	}

	content := &domain.LibraryContent{
		Items: items,
	}

	if result.LastEvaluatedKey != nil {
		nextToken, err := serializeLek(result.LastEvaluatedKey)
		if err != nil {
			log.Error().Str("id", libraryId).Msg("Unable to serialize continuation token")
			return nil, errors.New("unable to serialize continuation token")
		}
		content.ContinuationToken = *nextToken
	}

	return content, nil
}

// PaginationState encodes collection context for resuming mid-collection pagination
type PaginationState struct {
	LastEvaluatedKey map[string]types.AttributeValue `json:"lek,omitempty"`
	// CollectionContexts tracks all collections that may have items on the next page
	// (ItemCount > fetched items count). Allows proper grouping across page boundaries.
	CollectionContexts []*CollectionContext `json:"cols,omitempty"`
}

// CollectionContext holds the active collection when pagination splits a collection
type CollectionContext struct {
	Id          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"desc,omitempty"`
	ItemCount   int    `json:"cnt"` // Total items in collection (for UI display)
}

// QueryLibraryContentGrouped returns library content with collections nested with their items.
// Uses two-pass grouping: first collects all records, then groups items into their collections
// by collectionId (not relying on sort order, which can break when standalone item titles
// start with a collection name due to space sorting before #).
func (d *dynamo) QueryLibraryContentGrouped(ownerId string, libraryId string, continuationToken string, pageSize int) (*domain.GroupedLibraryContent, error) {
	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		IndexName:              aws.String("GSI1"),
		KeyConditionExpression: aws.String("#GSI1PK = :gsi1pk and begins_with(#GSI1SK,:library_item_prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":gsi1pk": &types.AttributeValueMemberS{
				Value: persistence.MakeLibraryItemGSI1PK(ownerId, libraryId),
			},
			":library_item_prefix": &types.AttributeValueMemberS{
				Value: "item#",
			},
		},
		ExpressionAttributeNames: map[string]string{
			"#GSI1PK": "GSI1PK",
			"#GSI1SK": "GSI1SK",
		},
		Limit: aws.Int32(int32(pageSize)),
	}

	// Decode pagination state (includes collection context)
	var paginationState *PaginationState
	if continuationToken != "" {
		state, err := deserializePaginationState(continuationToken)
		if err != nil {
			log.Error().Str("libraryId", libraryId).Msgf("Unable to deserialize pagination state: %s", err.Error())
			return nil, errors.New("unable to deserialize continuation token")
		}
		paginationState = state
		if state.LastEvaluatedKey != nil {
			query.ExclusiveStartKey = state.LastEvaluatedKey
		}
	}

	result, err := d.client.Query(context.TODO(), &query)
	if err != nil {
		log.Error().Str("libraryId", libraryId).Msgf("Failed to query library content: %s", err.Error())
		return nil, err
	}

	// Two-pass grouping algorithm:
	// Pass 1: Parse all records, build collections map and ordered list of all entities
	// Pass 2: Assign items to their collections, build final output

	// Collections indexed by ID for quick lookup
	collectionsMap := make(map[string]*domain.LibraryItem)
	// Track which items belong to which collection (collectionId -> list of items)
	collectionItems := make(map[string][]*domain.LibraryItem)
	// Ordered list of entity IDs/types as they appear in query results (for output ordering)
	type entityRef struct {
		id           string
		isCollection bool
	}
	orderedEntities := []entityRef{}
	// Standalone items (no collection)
	standaloneItems := make(map[string]*domain.LibraryItem)

	// If resuming from pagination, restore all collections that may have items on this page
	// This ensures items can find their parent collection even if it was on a previous page
	var partialCollections []*domain.LibraryItem
	if paginationState != nil && len(paginationState.CollectionContexts) > 0 {
		for _, ctx := range paginationState.CollectionContexts {
			partialColl := &domain.LibraryItem{
				Id:        ctx.Id,
				Title:     ctx.Name,
				Summary:   ctx.Description,
				OwnerId:   ownerId,
				LibraryId: libraryId,
				Type:      domain.ItemCollection,
				Items:     []*domain.LibraryItem{},
				ItemCount: ctx.ItemCount,
				Partial:   true,
			}
			collectionsMap[partialColl.Id] = partialColl
			partialCollections = append(partialCollections, partialColl)
		}
	}

	// Pass 1: Parse all records
	for _, item := range result.Items {
		entityTypeAttr, ok := item["EntityType"]
		if !ok {
			log.Warn().Msg("Record missing EntityType, skipping")
			continue
		}
		entityType := entityTypeAttr.(*types.AttributeValueMemberS).Value

		if entityType == string(persistence.TypeCollection) {
			record := persistence.Collection{}
			if err := attributevalue.UnmarshalMap(item, &record); err != nil {
				log.Warn().Msgf("Failed to unmarshal collection: %s", err.Error())
				continue
			}

			collection := &domain.LibraryItem{
				Id:        record.Id,
				Title:     record.Name,
				Summary:   record.Description,
				OwnerId:   record.OwnerId,
				LibraryId: record.LibraryId,
				Type:      domain.ItemCollection,
				UpdatedAt: record.UpdatedAt,
				Items:     []*domain.LibraryItem{},
				ItemCount: record.ItemCount,
				Partial:   false,
			}
			collectionsMap[record.Id] = collection
			orderedEntities = append(orderedEntities, entityRef{id: record.Id, isCollection: true})
		} else {
			// BOOK or VIDEO item
			record := persistence.LibraryItem{}
			if err := attributevalue.UnmarshalMap(item, &record); err != nil {
				log.Warn().Msgf("Failed to unmarshal library item: %s", err.Error())
				continue
			}

			domainItem := mapRecordToLibraryItem(&record)

			if record.CollectionId != nil && *record.CollectionId != "" {
				// Item belongs to a collection - add to collection items map
				collectionItems[*record.CollectionId] = append(collectionItems[*record.CollectionId], domainItem)
			} else {
				// Standalone item
				standaloneItems[record.Id] = domainItem
				orderedEntities = append(orderedEntities, entityRef{id: record.Id, isCollection: false})
			}
		}
	}

	// Pass 2: Assign items to their collections
	for collId, items := range collectionItems {
		if collection, exists := collectionsMap[collId]; exists {
			collection.Items = append(collection.Items, items...)
		} else {
			// Collection not in this page - items appear as standalone with their collection info preserved
			for _, item := range items {
				standaloneItems[item.Id] = item
				orderedEntities = append(orderedEntities, entityRef{id: item.Id, isCollection: false})
			}
		}
	}

	// Pass 3: Build output maintaining query order
	// First, add partial collections from previous pages that have items on this page
	outputItems := []*domain.LibraryItem{}
	for _, partialColl := range partialCollections {
		if len(partialColl.Items) > 0 {
			outputItems = append(outputItems, partialColl)
		}
	}

	// Add entities in query order
	for _, ref := range orderedEntities {
		if ref.isCollection {
			if coll, ok := collectionsMap[ref.id]; ok {
				outputItems = append(outputItems, coll)
			}
		} else {
			if item, ok := standaloneItems[ref.id]; ok {
				outputItems = append(outputItems, item)
			}
		}
	}

	// Build continuation token with collection context
	content := &domain.GroupedLibraryContent{
		Items: outputItems,
	}

	if result.LastEvaluatedKey != nil {
		newState := &PaginationState{
			LastEvaluatedKey: result.LastEvaluatedKey,
		}

		// Track ALL collections that might have items on the next page
		// This includes both collections from this page and partial collections from pagination
		// that still have remaining items
		for _, coll := range collectionsMap {
			if coll.ItemCount > len(coll.Items) {
				newState.CollectionContexts = append(newState.CollectionContexts, &CollectionContext{
					Id:          coll.Id,
					Name:        coll.Title,
					Description: coll.Summary,
					ItemCount:   coll.ItemCount,
				})
			}
		}

		nextToken, err := serializePaginationState(newState)
		if err != nil {
			log.Error().Str("libraryId", libraryId).Msg("Unable to serialize pagination state")
			return nil, errors.New("unable to serialize continuation token")
		}
		content.ContinuationToken = *nextToken
	}

	return content, nil
}

// mapRecordToLibraryItem converts persistence.LibraryItem to domain.LibraryItem
func mapRecordToLibraryItem(record *persistence.LibraryItem) *domain.LibraryItem {
	return &domain.LibraryItem{
		Id:             record.Id,
		Title:          record.Title,
		OwnerId:        record.OwnerId,
		OwnerName:      record.OwnerName,
		LibraryId:      record.LibraryId,
		LibraryName:    record.LibraryName,
		Summary:        record.Summary,
		Authors:        record.Authors,
		Isbn:           record.Isbn,
		UpdatedAt:      record.UpdatedAt,
		Type:           domain.ItemType(record.Type),
		PictureUrl:     record.PictureUrl,
		LentTo:         record.LentTo,
		CollectionId:   record.CollectionId,
		CollectionName: record.CollectionName,
		Order:          record.Order,
		Directors:      record.Directors,
		Cast:           record.Cast,
		ReleaseYear:    record.ReleaseYear,
		Duration:       record.Duration,
		TmdbId:         record.TmdbId,
	}
}

// paginationStateJSON is the JSON-serializable version of PaginationState
// types.AttributeValue can't be directly JSON marshaled, so we convert to map[string]interface{}
type paginationStateJSON struct {
	LastEvaluatedKey   map[string]interface{} `json:"lek,omitempty"`
	CollectionContexts []*CollectionContext   `json:"cols,omitempty"`
}

func serializePaginationState(state *PaginationState) (*string, error) {
	// Convert types.AttributeValue map to interface{} map for JSON serialization
	var lekMap map[string]interface{}
	if state.LastEvaluatedKey != nil {
		if err := attributevalue.UnmarshalMap(state.LastEvaluatedKey, &lekMap); err != nil {
			return nil, err
		}
	}

	jsonState := paginationStateJSON{
		LastEvaluatedKey:   lekMap,
		CollectionContexts: state.CollectionContexts,
	}

	data, err := json.Marshal(jsonState)
	if err != nil {
		return nil, err
	}

	// Encrypt using same pattern as serializeLek
	key, err := getSecretKey()
	if err != nil {
		return nil, err
	}

	aesBlock, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(aesBlock)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	_, err = rand.Read(nonce)
	if err != nil {
		return nil, err
	}

	ciphertext := gcm.Seal(nonce, nonce, data, nil)
	output := base64.StdEncoding.EncodeToString(ciphertext)

	return &output, nil
}

func deserializePaginationState(token string) (*PaginationState, error) {
	// Decrypt using same pattern as deserializeLek
	dec, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return nil, err
	}

	key, err := getSecretKey()
	if err != nil {
		return nil, err
	}

	aesBlock, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(aesBlock)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(dec) < nonceSize {
		return nil, errors.New("continuation token is too short")
	}
	nonce, ciphertext := dec[:nonceSize], dec[nonceSize:]

	plaintext, err := gcm.Open(nil, []byte(nonce), []byte(ciphertext), nil)
	if err != nil {
		return nil, err
	}

	var jsonState paginationStateJSON
	if err := json.Unmarshal(plaintext, &jsonState); err != nil {
		return nil, err
	}

	// Convert interface{} map back to types.AttributeValue map
	var lek map[string]types.AttributeValue
	if jsonState.LastEvaluatedKey != nil {
		lek, err = attributevalue.MarshalMap(jsonState.LastEvaluatedKey)
		if err != nil {
			return nil, err
		}
	}

	return &PaginationState{
		LastEvaluatedKey:   lek,
		CollectionContexts: jsonState.CollectionContexts,
	}, nil
}

// GetMaxOrderInCollection returns the maximum order value among items in a collection.
// Returns 0 if the collection has no items.
func (d *dynamo) GetMaxOrderInCollection(ownerId string, libraryId string, collectionId string) (int, error) {
	// Query all items in the library and filter by collectionId
	// We use a filter expression since there's no GSI on collectionId
	query := dynamodb.QueryInput{
		TableName:              aws.String(tableName),
		IndexName:              aws.String("GSI1"),
		KeyConditionExpression: aws.String("#GSI1PK = :gsi1pk and begins_with(#GSI1SK,:library_item_prefix)"),
		FilterExpression:       aws.String("#CollectionId = :collectionId"),
		ProjectionExpression:   aws.String("#Order"),
		ExpressionAttributeNames: map[string]string{
			"#GSI1PK":       "GSI1PK",
			"#GSI1SK":       "GSI1SK",
			"#CollectionId": "CollectionId",
			"#Order":        "Order",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":gsi1pk": &types.AttributeValueMemberS{
				Value: persistence.MakeLibraryItemGSI1PK(ownerId, libraryId),
			},
			":library_item_prefix": &types.AttributeValueMemberS{
				Value: "item#",
			},
			":collectionId": &types.AttributeValueMemberS{
				Value: collectionId,
			},
		},
	}

	maxOrder := 0

	// Paginate through all items to find max order
	for {
		result, err := d.client.Query(context.TODO(), &query)
		if err != nil {
			log.Error().Str("collectionId", collectionId).Msgf("Failed to query collection items: %s", err.Error())
			return 0, err
		}

		for _, item := range result.Items {
			if orderAttr, ok := item["Order"]; ok {
				if orderVal, ok := orderAttr.(*types.AttributeValueMemberN); ok {
					var order int
					if _, err := fmt.Sscanf(orderVal.Value, "%d", &order); err == nil {
						if order > maxOrder {
							maxOrder = order
						}
					}
				}
			}
		}

		if result.LastEvaluatedKey == nil {
			break
		}
		query.ExclusiveStartKey = result.LastEvaluatedKey
	}

	return maxOrder, nil
}
