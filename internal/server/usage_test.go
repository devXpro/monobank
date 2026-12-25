package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/core"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

// countingStore counts the usage scans of the store under it and fails them on demand.
type countingStore struct {
	*store.Memory
	mu    sync.Mutex
	scans int
	fail  bool
}

func (c *countingStore) Usage(ctx context.Context) (map[string]int64, int64, error) {
	c.mu.Lock()
	c.scans++
	fail := c.fail
	c.mu.Unlock()
	if fail {
		return nil, 0, errors.New("the database is down")
	}
	return c.Memory.Usage(ctx)
}

func TestUsage(t *testing.T) {
	ctx := context.Background()
	st := &countingStore{Memory: store.NewMemory()}
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := core.New(core.Config{Store: st, KEK: vault.NewDataKey(), Log: log, Now: func() time.Time { return now }})
	require.NoError(t, err)
	s := &server{svc: svc, log: log}
	get := func() (int, string) {
		rec := httptest.NewRecorder()
		s.usage(rec, httptest.NewRequest(http.MethodGet, contract.PathUsage, nil))
		return rec.Code, rec.Body.String()
	}

	code, body := get()
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"accounts":[],"shared":0}`, body, "no family yet: an empty list, never null")

	require.NoError(t, st.Put(ctx, store.Record{Account: "acc_b", WrappedKey: make([]byte, 60)}))
	require.NoError(t, st.Put(ctx, store.Record{Account: "acc_a", WrappedKey: make([]byte, 60), Token: make([]byte, 100)}))
	code, body = get()
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"accounts":[],"shared":0}`, body, "within 5 minutes the cached answer")
	assert.Equal(t, 1, st.scans)

	now = now.Add(5 * time.Minute)
	acc, _, err := st.Memory.Usage(ctx)
	require.NoError(t, err)
	code, body = get()
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"accounts":[{"account":"acc_a","bytes":`+itoa(acc["acc_a"])+`},{"account":"acc_b","bytes":`+
		itoa(acc["acc_b"])+`}],"shared":0}`, body, "rescanned after 5 minutes, sorted by account")
	assert.Equal(t, 2, st.scans)

	now = now.Add(5 * time.Minute)
	st.fail = true
	code, body = get()
	assert.Equal(t, http.StatusInternalServerError, code)
	assert.NotContains(t, body, "database", "no detail")
	st.fail = false
	code, _ = get()
	assert.Equal(t, http.StatusOK, code, "an error is not cached")
	assert.Equal(t, 4, st.scans)
}

func TestUsageNeedsTheHub(t *testing.T) {
	r := start(t)
	resp, err := http.Get(r.ts.URL + contract.PathUsage)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
