package processing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/rs/zerolog"
)

// fakeBatch answers each BatchExecuteStatement call with the next scripted outcome and
// records the size of every call, so chunking and error accounting can be checked
// without DynamoDB.
type fakeBatch struct {
	calls    []int
	outcomes []func(in *dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error)
}

func (f *fakeBatch) BatchExecuteStatement(_ context.Context, in *dynamodb.BatchExecuteStatementInput, _ ...func(*dynamodb.Options)) (*dynamodb.BatchExecuteStatementOutput, error) {
	f.calls = append(f.calls, len(in.Statements))
	outcome := f.outcomes[len(f.calls)-1]
	return outcome(in)
}

// allApplied answers one empty response per statement, which is how DynamoDB reports success.
func allApplied(in *dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error) {
	return &dynamodb.BatchExecuteStatementOutput{Responses: make([]types.BatchStatementResponse, len(in.Statements))}, nil
}

// statement builds a request shaped like the handlers' own: the item key is always the
// last two parameters (PK, SK).
func statement(n int) types.BatchStatementRequest {
	return types.BatchStatementRequest{
		Statement: aws.String(`UPDATE "alexandria" SET CollectionName=? WHERE PK=? AND SK=?`),
		Parameters: []types.AttributeValue{
			&types.AttributeValueMemberS{Value: "name"},
			&types.AttributeValueMemberS{Value: "owner#O1"},
			&types.AttributeValueMemberS{Value: fmt.Sprintf("library#L1#item#%03d", n)},
		},
	}
}

func statements(n int) []types.BatchStatementRequest {
	out := make([]types.BatchStatementRequest, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, statement(i))
	}
	return out
}

// A statement DynamoDB rejects does not fail the call: it comes back as an error in its own
// response slot. This is exactly what hid the comma-separated SET bug, so each one must be
// counted as not applied and logged with the item it was meant for.
func TestExecuteStatements_CountsAndLogsPerStatementErrors(t *testing.T) {
	fake := &fakeBatch{outcomes: []func(*dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error){
		func(in *dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error) {
			out, _ := allApplied(in)
			out.Responses[1].Error = &types.BatchStatementError{
				Code:    types.BatchStatementErrorCodeEnumValidationError,
				Message: aws.String("Statement wasn't well formed"),
			}
			return out, nil
		},
	}}
	var logs bytes.Buffer

	applied := executeStatements(fake, statements(3), zerolog.New(&logs))

	if applied != 2 {
		t.Fatalf("applied = %d, want 2", applied)
	}
	got := logs.String()
	for _, want := range []string{"ValidationError", "Statement wasn't well formed", "owner#O1", "library#L1#item#001", `"level":"error"`} {
		if !strings.Contains(got, want) {
			t.Errorf("log %q does not contain %q", got, want)
		}
	}
	if strings.Contains(got, "library#L1#item#000") || strings.Contains(got, "library#L1#item#002") {
		t.Errorf("log names an item whose statement was applied: %q", got)
	}
}

// BatchExecuteStatement accepts at most 25 statements per call.
func TestExecuteStatements_SendsAtMostTwentyFivePerCall(t *testing.T) {
	fake := &fakeBatch{outcomes: []func(*dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error){allApplied, allApplied}}

	applied := executeStatements(fake, statements(30), zerolog.Nop())

	if applied != 30 {
		t.Fatalf("applied = %d, want 30", applied)
	}
	if len(fake.calls) != 2 || fake.calls[0] != 25 || fake.calls[1] != 5 {
		t.Fatalf("call sizes = %v, want [25 5]", fake.calls)
	}
}

// A failed call applies nothing from its chunk, but the next chunk is still attempted.
func TestExecuteStatements_AFailedCallAppliesNothingFromItsChunkAndCarriesOn(t *testing.T) {
	fake := &fakeBatch{outcomes: []func(*dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error){
		func(*dynamodb.BatchExecuteStatementInput) (*dynamodb.BatchExecuteStatementOutput, error) {
			return nil, errors.New("throttled")
		},
		allApplied,
	}}
	var logs bytes.Buffer

	applied := executeStatements(fake, statements(30), zerolog.New(&logs))

	if applied != 5 {
		t.Fatalf("applied = %d, want 5", applied)
	}
	if got := logs.String(); !strings.Contains(got, "throttled") || !strings.Contains(got, `"level":"error"`) {
		t.Errorf("log %q does not report the failed call at error level", got)
	}
}
