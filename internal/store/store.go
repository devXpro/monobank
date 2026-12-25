// Package store keeps one record per account (family): the setup and the cached balance. Sensitive
// fields arrive sealed by the vault; the store never sees a token or a balance in the clear.
package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// DefaultDatabase is the database when the URL names none.
const DefaultDatabase = "monobank"

// ErrNotFound is an account without a record.
var ErrNotFound = errors.New("store: no record")

// Cache is one cached answer of the bank.
type Cache struct {
	Data    []byte    `bson:"data,omitempty"`     // the sealed JSON of the answer
	At      time.Time `bson:"at,omitempty"`       // when Data was fetched
	TriedAt time.Time `bson:"tried_at,omitempty"` // the last request to the bank, answered or not
}

// Record is the module's state for one account.
type Record struct {
	Account     string `bson:"_id"`
	WrappedKey  []byte `bson:"wrapped_key"`
	Token       []byte `bson:"token,omitempty"` // sealed
	Card        string `bson:"card,omitempty"`  // the card's last 4 digits
	BankAccount string `bson:"bank_account,omitempty"`
	// SetupError is the code of the last failed setup check ("" after a good one).
	SetupError string `bson:"setup_error,omitempty"`
	// BankError is the code of the last failed bank call of a tool ("" after a good one).
	BankError string `bson:"bank_error,omitempty"`
	Info      Cache  `bson:"info"`
}

// Store is where records live.
type Store interface {
	Get(ctx context.Context, account string) (Record, error)
	Put(ctx context.Context, r Record) error
	Delete(ctx context.Context, account string) error
	Ping(ctx context.Context) error
	// Usage is the bytes the store keeps for each account (family) and the bytes that belong to none: the sizes of
	// the stored documents, as BSON. Every document here is one account's, so shared is 0.
	Usage(ctx context.Context) (map[string]int64, int64, error)
}

// Memory is a Store in memory, for tests.
type Memory struct {
	mu   sync.Mutex
	recs map[string]Record
}

// NewMemory returns an empty Memory.
func NewMemory() *Memory { return &Memory{recs: map[string]Record{}} }

// Get returns the account's record or ErrNotFound.
func (m *Memory) Get(_ context.Context, account string) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recs[account]
	if !ok {
		return Record{}, ErrNotFound
	}
	return r, nil
}

// Put replaces the account's record.
func (m *Memory) Put(_ context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs[r.Account] = r
	return nil
}

// Delete removes the account's record; no record is no error.
func (m *Memory) Delete(_ context.Context, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.recs, account)
	return nil
}

// Ping always answers.
func (m *Memory) Ping(context.Context) error { return nil }

// Usage sums each account's record as BSON, the size Mongo would store.
func (m *Memory) Usage(context.Context) (map[string]int64, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acc := map[string]int64{}
	for id, r := range m.recs {
		raw, err := bson.Marshal(r)
		if err != nil {
			return nil, 0, fmt.Errorf("store: usage: %w", err)
		}
		acc[id] += int64(len(raw))
	}
	return acc, 0, nil
}
