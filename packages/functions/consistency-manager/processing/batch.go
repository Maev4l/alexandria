package processing

import (
	"context"

	"alexandria.isnan.eu/functions/internal/slices"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/rs/zerolog"
)

// maxStatementsPerBatch is BatchExecuteStatement's hard limit: a larger call is rejected whole.
const maxStatementsPerBatch = 25

// batchExecutor is the single DynamoDB call the handlers use to write. It is an interface so
// the per-statement error accounting below can be tested without DynamoDB.
type batchExecutor interface {
	BatchExecuteStatement(ctx context.Context, params *dynamodb.BatchExecuteStatementInput, optFns ...func(*dynamodb.Options)) (*dynamodb.BatchExecuteStatementOutput, error)
}

// executeStatements runs the statements in chunks and returns how many DynamoDB applied.
//
// A statement DynamoDB rejects (malformed, failed condition, throttled item…) does NOT fail the
// call: it comes back as an Error in its own slot of Responses, in request order. The handlers
// used to check only the call's error, so collection renames and deletes written with a
// comma-separated SET were rejected statement by statement while the Lambda logged success.
// Every rejected statement is therefore logged here, at error level, with the item it targeted,
// and callers report the applied count rather than the attempted one.
//
// A failed call (network, throttling of the whole request) applies nothing from its chunk; the
// remaining chunks are still attempted, because each item update is independent.
func executeStatements(client batchExecutor, statements []types.BatchStatementRequest, logger zerolog.Logger) int {
	applied := 0
	for _, chunk := range slices.ChunkBy(statements, maxStatementsPerBatch) {
		out, err := client.BatchExecuteStatement(context.TODO(), &dynamodb.BatchExecuteStatementInput{
			Statements: chunk,
		})
		if err != nil {
			logger.Error().Err(err).Int("statements", len(chunk)).Msg("Batch call failed, none of its statements were applied")
			continue
		}

		for i, response := range out.Responses {
			if response.Error == nil {
				applied++
				continue
			}
			pk, sk := itemKey(chunk[i])
			logger.Error().
				Str("code", string(response.Error.Code)).
				Str("reason", aws.ToString(response.Error.Message)).
				Str("PK", pk).
				Str("SK", sk).
				Msg("DynamoDB rejected the update for this item")
		}
	}
	return applied
}

// logOutcome writes the handler's summary line. It reports what was applied, not what was
// attempted, and raises the level to error when anything was left behind, so a partial
// propagation is visible in CloudWatch instead of reading as success.
func logOutcome(logger zerolog.Logger, applied, attempted int, what string) {
	if applied == attempted {
		logger.Info().Int("applied", applied).Msgf("Updated %d items: %s", applied, what)
		return
	}
	logger.Error().Int("applied", applied).Int("attempted", attempted).
		Msgf("Updated only %d of %d items: %s", applied, attempted, what)
}

// itemKey returns the PK and SK a statement targets. Every statement the handlers build ends
// with "WHERE PK=? AND SK=?", so the key is always the last two parameters.
func itemKey(statement types.BatchStatementRequest) (string, string) {
	n := len(statement.Parameters)
	if n < 2 {
		return "", ""
	}
	return stringValue(statement.Parameters[n-2]), stringValue(statement.Parameters[n-1])
}

func stringValue(v types.AttributeValue) string {
	if s, ok := v.(*types.AttributeValueMemberS); ok {
		return s.Value
	}
	return ""
}
