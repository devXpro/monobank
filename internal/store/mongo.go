package store

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Mongo is the Store in the managed database: one collection, one document per account.
type Mongo struct {
	client *mongo.Client
	col    *mongo.Collection
}

// OpenMongo connects and pings.
func OpenMongo(ctx context.Context, url, database string) (*Mongo, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(url))
	if err != nil {
		return nil, errors.New("store: the database URL is not usable") // the error may quote the URL
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("store: the database does not answer: %w", err)
	}
	return &Mongo{client: client, col: client.Database(database).Collection("accounts")}, nil
}

// Close disconnects.
func (m *Mongo) Close(ctx context.Context) error { return m.client.Disconnect(ctx) }

// Get returns the account's record or ErrNotFound.
func (m *Mongo) Get(ctx context.Context, account string) (Record, error) {
	var r Record
	err := m.col.FindOne(ctx, bson.M{"_id": account}).Decode(&r)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("store: get: %w", err)
	}
	return r, nil
}

// Put replaces the account's record.
func (m *Mongo) Put(ctx context.Context, r Record) error {
	_, err := m.col.ReplaceOne(ctx, bson.M{"_id": r.Account}, r, options.Replace().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("store: put: %w", err)
	}
	return nil
}

// Delete removes the account's record; no record is no error.
func (m *Mongo) Delete(ctx context.Context, account string) error {
	if _, err := m.col.DeleteOne(ctx, bson.M{"_id": account}); err != nil {
		return fmt.Errorf("store: delete: %w", err)
	}
	return nil
}

// Usage sums the stored size of each account's document ($bsonSize) in one aggregate over the collection, grouped
// by the account (_id). A document without an account would be shared; there is none.
func (m *Mongo) Usage(ctx context.Context) (map[string]int64, int64, error) {
	cur, err := m.col.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$_id"}, {Key: "bytes", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$bsonSize", Value: "$$ROOT"}}}}}}}},
	})
	if err != nil {
		return nil, 0, fmt.Errorf("store: usage: %w", err)
	}
	var rows []struct {
		Account *string `bson:"_id"`
		Bytes   int64   `bson:"bytes"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, 0, fmt.Errorf("store: usage: %w", err)
	}
	acc, shared := map[string]int64{}, int64(0)
	for _, r := range rows {
		if r.Account == nil || *r.Account == "" {
			shared += r.Bytes
			continue
		}
		acc[*r.Account] += r.Bytes
	}
	return acc, shared, nil
}

// Ping checks the database answers.
func (m *Mongo) Ping(ctx context.Context) error { return m.client.Ping(ctx, nil) }
