//go:build integration

package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/monobank/internal/testmongo"
)

func TestMain(m *testing.M) { os.Exit(testmongo.Main(m)) }

func TestMongo(t *testing.T) {
	ctx := context.Background()
	m, err := OpenMongo(ctx, testmongo.URL(), "monobank_test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close(ctx) })

	_, err = m.Get(ctx, "acc_a")
	require.ErrorIs(t, err, ErrNotFound)

	at := time.Now().UTC().Truncate(time.Millisecond)
	r := Record{Account: "acc_a", WrappedKey: []byte{1}, Token: []byte{2}, Card: "1234", BankAccount: "x",
		Info: Cache{Data: []byte{3}, At: at, TriedAt: at}}
	require.NoError(t, m.Put(ctx, r))
	r.Card = "5678"
	require.NoError(t, m.Put(ctx, r))
	got, err := m.Get(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, "5678", got.Card)
	assert.True(t, at.Equal(got.Info.At))

	require.NoError(t, m.Delete(ctx, "acc_a"))
	require.NoError(t, m.Delete(ctx, "acc_a"))
	_, err = m.Get(ctx, "acc_a")
	require.ErrorIs(t, err, ErrNotFound)
}
