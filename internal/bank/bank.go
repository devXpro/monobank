// Package bank is a client of the monobank personal API (https://api.monobank.ua/docs/): the client's accounts
// with their balances, and the public exchange rates. A personal token is read-only; the bank answers
// client-info at most once a minute per token.
package bank

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBaseURL is the API's address.
const DefaultBaseURL = "https://api.monobank.ua"

var (
	// ErrToken is the bank refusing the token.
	ErrToken = errors.New("bank: the token is refused")
	// ErrRateLimited is the bank's "one request a minute".
	ErrRateLimited = errors.New("bank: too many requests")
)

// Account is one account of client-info. Balance and CreditLimit are in minor units (kopecks).
type Account struct {
	ID           string   `json:"id"`
	Balance      int64    `json:"balance"`
	CreditLimit  int64    `json:"creditLimit"`
	Type         string   `json:"type"`
	CurrencyCode int      `json:"currencyCode"`
	MaskedPan    []string `json:"maskedPan"`
}

// ClientInfo is the part of client-info the module uses. The client's name and the jars are left out on purpose.
type ClientInfo struct {
	Accounts []Account `json:"accounts"`
}

// Client calls the API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New returns a client of the real API.
func New() *Client {
	return &Client{BaseURL: DefaultBaseURL, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// ClientInfo returns the accounts of the token's owner.
func (c *Client) ClientInfo(ctx context.Context, token string) (ClientInfo, error) {
	var out ClientInfo
	err := c.get(ctx, token, "/personal/client-info", &out)
	return out, err
}

// Rate is one pair of the public /bank/currency: the price of CodeA in CodeB. Pairs with the hryvnia carry
// RateBuy and RateSell, or only RateCross.
type Rate struct {
	CodeA     int     `json:"currencyCodeA"`
	CodeB     int     `json:"currencyCodeB"`
	Date      int64   `json:"date"`
	RateBuy   float64 `json:"rateBuy"`
	RateSell  float64 `json:"rateSell"`
	RateCross float64 `json:"rateCross"`
}

// Rates returns monobank's public exchange rates. It takes no token; the bank refreshes them at most every 5
// minutes and limits how often one address asks.
func (c *Client) Rates(ctx context.Context) ([]Rate, error) {
	var out []Rate
	err := c.get(ctx, "", "/bank/currency", &out)
	return out, err
}

func (c *Client) get(ctx context.Context, token, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+path, http.NoBody)
	if err != nil {
		return fmt.Errorf("bank: build the request: %w", err)
	}
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// *url.Error names the URL, never the token (it is a header).
		return fmt.Errorf("bank: the API does not answer: %w", errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("bank: read the answer: %w", err)
	}
	var e struct {
		Description string `json:"errorDescription"`
	}
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(body, &e)
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || strings.Contains(e.Description, "Too many requests"):
		return ErrRateLimited
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		strings.Contains(e.Description, "X-Token"):
		return ErrToken
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("bank: the API answered %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("bank: the answer is not the expected JSON: %w", err)
	}
	return nil
}
