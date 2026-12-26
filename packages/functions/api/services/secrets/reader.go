// Package secrets reads the API keys that the services keep in SSM.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/rs/zerolog/log"
)

// Reader reads SecureString parameters and keeps them in memory, so that a warm Lambda asks SSM
// for each key only once.
type Reader struct {
	mu    sync.RWMutex
	cache map[string]string
	// fetch reads one parameter. It is a field so that tests run without AWS.
	fetch func(ctx context.Context, name string) (string, error)
}

// NewReader returns a Reader of the parameters of region.
func NewReader(region string) *Reader {
	return &Reader{
		cache: map[string]string{},
		fetch: func(ctx context.Context, name string) (string, error) {
			return fetchParameter(ctx, region, name)
		},
	}
}

// Get returns the value of the parameter name. A failed read is not cached: the next call tries
// again, so that a passing SSM error does not last as long as the Lambda does.
func (r *Reader) Get(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", errors.New("no parameter name")
	}

	r.mu.RLock()
	value, ok := r.cache[name]
	r.mu.RUnlock()
	if ok {
		return value, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Another caller may have read it while this one waited for the lock.
	if value, ok := r.cache[name]; ok {
		return value, nil
	}

	value, err := r.fetch(ctx, name)
	if err != nil {
		log.Warn().Str("param", name).Err(err).Msg("Secrets: failed to read parameter")
		return "", fmt.Errorf("reading parameter %s: %w", name, err)
	}

	r.cache[name] = value
	log.Info().Str("param", name).Msg("Secrets: parameter loaded and cached")
	return value, nil
}

func fetchParameter(ctx context.Context, region, name string) (string, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return "", fmt.Errorf("loading AWS config: %w", err)
	}

	withDecryption := true
	output, err := ssm.NewFromConfig(cfg).GetParameter(ctx, &ssm.GetParameterInput{
		Name:           &name,
		WithDecryption: &withDecryption,
	})
	if err != nil {
		return "", err
	}
	return *output.Parameter.Value, nil
}
