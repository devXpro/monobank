package bank

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClient(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/bank/currency":
			assert.Empty(t, r.Header.Get("X-Token"))
			_, _ = w.Write([]byte(`[{"currencyCodeA":985,"currencyCodeB":980,"date":1,"rateCross":11.4}]`))
		case r.Header.Get("X-Token") == "good":
			_, _ = w.Write([]byte(`{"clientId":"x","name":"Somebody","accounts":[{"id":"a1","balance":12345,"creditLimit":0,"type":"white","currencyCode":980,"maskedPan":["537541******1234"]}]}`))
		case r.Header.Get("X-Token") == "busy":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"errorDescription":"Too many requests"}`))
		case r.Header.Get("X-Token") == "odd":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorDescription":"Unknown 'X-Token'"}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errorDescription":"Unknown 'X-Token'"}`))
		}
	}))
	t.Cleanup(ts.Close)
	c := &Client{BaseURL: ts.URL, HTTP: ts.Client()}
	ctx := context.Background()

	info, err := c.ClientInfo(ctx, "good")
	require.NoError(t, err)
	require.Len(t, info.Accounts, 1)
	assert.Equal(t, Account{ID: "a1", Balance: 12345, Type: "white", CurrencyCode: 980, MaskedPan: []string{"537541******1234"}}, info.Accounts[0])

	_, err = c.ClientInfo(ctx, "busy")
	require.ErrorIs(t, err, ErrRateLimited)
	_, err = c.ClientInfo(ctx, "bad")
	require.ErrorIs(t, err, ErrToken)
	_, err = c.ClientInfo(ctx, "odd")
	require.ErrorIs(t, err, ErrToken)

	rates, err := c.Rates(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Rate{{CodeA: 985, CodeB: 980, Date: 1, RateCross: 11.4}}, rates)
}
