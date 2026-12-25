package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func bsonSize(t *testing.T, r Record) int64 {
	t.Helper()
	raw, err := bson.Marshal(r)
	require.NoError(t, err)
	return int64(len(raw))
}

func TestMemoryUsage(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := Record{Account: "acc_a", WrappedKey: []byte{1}, Token: []byte("sealed-token"), Card: "1234"}
	b := Record{Account: "acc_b", WrappedKey: []byte{1}, Info: Cache{Data: make([]byte, 500)}}
	require.NoError(t, m.Put(ctx, a))
	require.NoError(t, m.Put(ctx, b))
	acc, shared, err := m.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"acc_a": bsonSize(t, a), "acc_b": bsonSize(t, b)}, acc)
	assert.Greater(t, acc["acc_b"], acc["acc_a"]+400)
	assert.Zero(t, shared)
}
