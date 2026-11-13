package dynamodb

import (
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// conditionFailed reports whether a write was rejected by its ConditionExpression, as
// opposed to failing for infrastructure reasons. Single-item writes surface the
// condition as ConditionalCheckFailedException, while a TransactWriteItems wraps it in
// TransactionCanceledException with one cancellation reason per item; only the former
// two mean "the precondition did not hold" and may become a domain not-found error.
func conditionFailed(err error) bool {
	var single *types.ConditionalCheckFailedException
	if errors.As(err, &single) {
		return true
	}

	var canceled *types.TransactionCanceledException
	if errors.As(err, &canceled) {
		for _, reason := range canceled.CancellationReasons {
			if reason.Code != nil && *reason.Code == "ConditionalCheckFailed" {
				return true
			}
		}
	}
	return false
}

// transactItemConditionFailed reports whether the transaction item at the given position was
// the one rejected by its condition. It lets a caller with several conditions in one
// transaction tell apart which precondition did not hold.
func transactItemConditionFailed(err error, index int) bool {
	var canceled *types.TransactionCanceledException
	if !errors.As(err, &canceled) || index >= len(canceled.CancellationReasons) {
		return false
	}
	code := canceled.CancellationReasons[index].Code
	return code != nil && *code == "ConditionalCheckFailed"
}
