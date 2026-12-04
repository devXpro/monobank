package core

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/bank"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

// fakeBank answers like monobank: one token "good" with a white UAH card *1234 and a black one *5678.
type fakeBank struct {
	mu        sync.Mutex
	infoCalls int
	rateCalls int
	infoErr   error
	ratesErr  error
	balance   int64
	accounts  []bank.Account
}

func newFakeBank() *fakeBank {
	return &fakeBank{balance: 114000, accounts: []bank.Account{
		{ID: "black", Balance: 600000, CreditLimit: 500000, Type: "black", CurrencyCode: 980, MaskedPan: []string{"537541******5678"}},
		{ID: "usd", Balance: 1000, Type: "black", CurrencyCode: 840, MaskedPan: []string{"444111******9999"}},
	}}
}

func (b *fakeBank) ClientInfo(_ context.Context, token string) (bank.ClientInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.infoCalls++
	if b.infoErr != nil {
		return bank.ClientInfo{}, b.infoErr
	}
	if token != "good" {
		return bank.ClientInfo{}, bank.ErrToken
	}
	accs := append([]bank.Account{{ID: "white", Balance: b.balance, Type: "white", CurrencyCode: 980,
		MaskedPan: []string{"537541******1234"}}}, b.accounts...)
	return bank.ClientInfo{Accounts: accs}, nil
}

func (b *fakeBank) Rates(context.Context) ([]bank.Rate, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rateCalls++
	if b.ratesErr != nil {
		return nil, b.ratesErr
	}
	return []bank.Rate{
		{CodeA: 840, CodeB: 980, RateBuy: 41, RateSell: 42},
		{CodeA: 985, CodeB: 980, RateCross: 11.4},
		{CodeA: 840, CodeB: 985, RateBuy: 3.6, RateSell: 3.7}, // not priced in UAH: ignored
	}, nil
}

func (b *fakeBank) calls() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.infoCalls, b.rateCalls
}

func (b *fakeBank) set(f func(b *fakeBank)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f(b)
}

type rig struct {
	svc   *Service
	bank  *fakeBank
	store *store.Memory
	now   time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{bank: newFakeBank(), store: store.NewMemory(), now: time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)}
	svc, err := New(Config{Store: r.store, Bank: r.bank, KEK: vault.NewDataKey(), Now: func() time.Time { return r.now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)
	r.svc = svc
	return r
}

func (r *rig) setup(t *testing.T, values map[string]string) contract.SetupState {
	t.Helper()
	st, err := r.svc.PutSetup(context.Background(), "acc_a", values)
	require.NoError(t, err)
	return st
}

func TestSetup(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)

	st, err := r.svc.Setup(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, contract.SetupState{Fields: map[string]bool{"token": false, "card": false}}, st)
	st = r.setup(t, map[string]string{})
	assert.False(t, st.Configured)
	_, err = r.store.Get(ctx, "acc_a")
	require.ErrorIs(t, err, store.ErrNotFound, "an empty PUT stores nothing")

	_, err = r.svc.PutSetup(ctx, "acc_a", map[string]string{"pin": "1"})
	require.ErrorIs(t, err, ErrUnknownKey)

	// Only the token: nothing to check yet.
	st = r.setup(t, map[string]string{"token": "good"})
	assert.Equal(t, contract.SetupState{Fields: map[string]bool{"token": true, "card": false}}, st)
	info, _ := r.bank.calls()
	assert.Zero(t, info)

	// A full card number: only the last 4 digits are kept; the card is found.
	st = r.setup(t, map[string]string{"card": "5375 4100 1111 1234"})
	assert.Equal(t, contract.SetupState{Fields: map[string]bool{"token": true, "card": true}, Configured: true}, st)
	rec, err := r.store.Get(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, "1234", rec.Card)
	assert.Equal(t, "white", rec.BankAccount)
	assert.NotContains(t, string(rec.Token), "good", "the token is sealed")

	st = r.setup(t, map[string]string{"card": "0000"})
	assert.Equal(t, CodeCardNotFound, st.Error)
	assert.False(t, st.Configured)

	st = r.setup(t, map[string]string{"card": "12"})
	assert.Equal(t, CodeInvalidCard, st.Error)
	assert.False(t, st.Fields["card"])

	r.bank.set(func(b *fakeBank) {
		b.accounts = append(b.accounts, bank.Account{ID: "eur", CurrencyCode: 978, MaskedPan: []string{"537541******1234"}})
	})
	st = r.setup(t, map[string]string{"card": "1234"})
	assert.Equal(t, CodeAmbiguousCard, st.Error)
	r.bank.set(func(b *fakeBank) { b.accounts = b.accounts[:len(b.accounts)-1] })

	st = r.setup(t, map[string]string{"token": "wrong", "card": "1234"})
	assert.Equal(t, CodeInvalidToken, st.Error)
	assert.Equal(t, "not set up", r.svc.Status(ctx, "acc_b").Detail)
	assert.Equal(t, contract.Status{Detail: "setup failed: invalid_token"}, r.svc.Status(ctx, "acc_a"))

	st = r.setup(t, map[string]string{"token": "good"})
	assert.True(t, st.Configured)
	assert.Empty(t, st.Error)
	assert.Equal(t, contract.Status{Configured: true, Healthy: true}, r.svc.Status(ctx, "acc_a"))

	st = r.setup(t, map[string]string{"token": ""})
	assert.Equal(t, contract.SetupState{Fields: map[string]bool{"token": false, "card": true}}, st)

	require.NoError(t, r.svc.DeleteAccount(ctx, "acc_a"))
	require.NoError(t, r.svc.DeleteAccount(ctx, "acc_a"))
	_, err = r.store.Get(ctx, "acc_a")
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestBalanceInZloty(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	_, err := r.svc.Balance(ctx, "acc_a")
	requireCode(t, err, CodeNotConfigured)

	r.setup(t, map[string]string{"token": "good", "card": "1234"})
	b, err := r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	// 1140.00 UAH at 11.4 UAH per złoty.
	require.NotNil(t, b.BalancePLN)
	assert.InDelta(t, 100.00, *b.BalancePLN, 1e-9)
	assert.InDelta(t, 1140.00, b.Balance, 1e-9)
	assert.Equal(t, "UAH", b.Currency)
	assert.Equal(t, "*1234", b.Card)
	assert.Equal(t, "white", b.CardType)
	assert.Equal(t, "2026-12-04 14:00", b.AsOf, "Warsaw time")
	assert.Equal(t, "1 PLN ≈ 11.40 UAH (monobank, 2026-12-04 14:00)", b.Rate)
	assert.Nil(t, b.CreditLimit)
	assert.Empty(t, b.Note)
	info, rates := r.bank.calls()
	assert.Equal(t, 1, info, "the setup's answer is the first balance")
	assert.Equal(t, 1, rates)

	// Within a minute: the cache, no call.
	r.now = r.now.Add(30 * time.Second)
	r.bank.set(func(b *fakeBank) { b.balance = 57000 })
	b, err = r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.InDelta(t, 100.00, *b.BalancePLN, 1e-9)
	info, _ = r.bank.calls()
	assert.Equal(t, 1, info)

	// After a minute: the bank again; the rates stay cached for 15 minutes.
	r.now = r.now.Add(31 * time.Second)
	b, err = r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.InDelta(t, 50.00, *b.BalancePLN, 1e-9)
	info, rates = r.bank.calls()
	assert.Equal(t, 2, info)
	assert.Equal(t, 1, rates)
}

func TestBalanceCreditAndOtherCurrency(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.setup(t, map[string]string{"token": "good", "card": "5678"})
	b, err := r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	require.NotNil(t, b.OwnFunds)
	assert.InDelta(t, 1000.00, *b.OwnFunds, 1e-9)
	assert.InDelta(t, 5000.00, *b.CreditLimit, 1e-9)
	assert.InDelta(t, 87.72, *b.OwnFundsPLN, 1e-9) // 1000 UAH / 11.4

	r.setup(t, map[string]string{"card": "9999"})
	b, err = r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, "USD", b.Currency)
	assert.InDelta(t, 36.40, *b.BalancePLN, 1e-9) // 10 USD * 41.5 / 11.4
	assert.Equal(t, "1 USD ≈ 3.64 PLN (monobank, 2026-12-04 14:00)", b.Rate)
}

func TestBalanceWhenTheBankFails(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.setup(t, map[string]string{"token": "good", "card": "1234"})

	// The bank refuses (rate limit): the last answer, with a note.
	r.now = r.now.Add(2 * time.Minute)
	r.bank.set(func(b *fakeBank) { b.infoErr = bank.ErrRateLimited })
	b, err := r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.InDelta(t, 1140.00, b.Balance, 1e-9)
	assert.Equal(t, "Monobank answers once a minute; this is its answer from 2026-12-04 14:00.", b.Note)
	assert.Equal(t, "2026-12-04 14:00", b.AsOf)

	// Asked again at once: no call to the bank.
	b, err = r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.NotEmpty(t, b.Note)
	info, _ := r.bank.calls()
	assert.Equal(t, 2, info)

	// The rates fail too, and nothing is cached yet in a new service: the balance only in hryvnias.
	r2 := newRig(t)
	r2.bank.set(func(b *fakeBank) { b.ratesErr = io.ErrUnexpectedEOF })
	r2.setup(t, map[string]string{"token": "good", "card": "1234"})
	b, err = r2.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.Nil(t, b.BalancePLN)
	assert.Contains(t, b.Note, "only in UAH")

	// The token is revoked: an error, the status unhealthy.
	r.now = r.now.Add(2 * time.Minute)
	r.bank.set(func(b *fakeBank) { b.infoErr = bank.ErrToken })
	_, err = r.svc.Balance(ctx, "acc_a")
	requireCode(t, err, CodeInvalidToken)
	assert.Equal(t, contract.Status{Configured: true, Detail: CodeInvalidToken}, r.svc.Status(ctx, "acc_a"))

	// It works again: healthy.
	r.now = r.now.Add(2 * time.Minute)
	r.bank.set(func(b *fakeBank) { b.infoErr = nil })
	_, err = r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, contract.Status{Configured: true, Healthy: true}, r.svc.Status(ctx, "acc_a"))
}

func TestSetupRetriedWhenTheBankWasBusy(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.bank.set(func(b *fakeBank) { b.infoErr = bank.ErrRateLimited })
	st := r.setup(t, map[string]string{"token": "good", "card": "1234"})
	assert.Equal(t, CodeRateLimited, st.Error)

	// Within the minute: not asked again.
	r.bank.set(func(b *fakeBank) { b.infoErr = nil })
	_, err := r.svc.Balance(ctx, "acc_a")
	requireCode(t, err, CodeRateLimited)
	info, _ := r.bank.calls()
	assert.Equal(t, 1, info)

	// Later the balance finds the card itself.
	r.now = r.now.Add(time.Minute)
	b, err := r.svc.Balance(ctx, "acc_a")
	require.NoError(t, err)
	assert.InDelta(t, 1140.00, b.Balance, 1e-9)
	st, err = r.svc.Setup(ctx, "acc_a")
	require.NoError(t, err)
	assert.True(t, st.Configured)
	assert.Empty(t, st.Error)
}

func TestAccountsAreApart(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.setup(t, map[string]string{"token": "good", "card": "1234"})
	_, err := r.svc.Balance(ctx, "acc_b")
	requireCode(t, err, CodeNotConfigured)
}

func TestAmount(t *testing.T) {
	assert.Equal(t, "0.05", Amount(5).String())
	assert.Equal(t, "-12.30", Amount(-1230).String())
	assert.Equal(t, "1140.00", Amount(114000).String())
	assert.Equal(t, Amount(-10000), plnRate{factor: 1 / 11.4}.toPLN(-114000))
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, code, e.Code)
	assert.NotEmpty(t, e.Words)
}
