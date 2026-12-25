// Package core is the module's logic: the per-family setup (a monobank token and the last 4 digits of one card)
// and the card's balance, also in złoty. The bank answers client-info once a minute per token, so its answer is
// cached for a minute and an older one is served, marked, when the bank refuses to answer.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/bank"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

// The setup keys of hub-module.yaml.
const (
	KeyToken = "token"
	KeyCard  = "card"
)

// The bank's limit: one client-info a minute per token.
const bankInterval = time.Minute

// Error codes: setup errors (shown by the hub's form) and tool errors.
const (
	CodeNotConfigured   = "not_configured"
	CodeInvalidToken    = "invalid_token"
	CodeInvalidCard     = "invalid_card"
	CodeCardNotFound    = "card_not_found"
	CodeAmbiguousCard   = "ambiguous_card"
	CodeRateLimited     = "rate_limited"
	CodeBankUnavailable = "bank_unavailable"
)

// ErrUnknownKey is a setup PUT naming a key the manifest does not declare.
var ErrUnknownKey = errors.New("core: unknown setup key")

// Error is a failure the caller can act on, in words an assistant can pass on.
type Error struct {
	Code  string
	Words string
}

func (e *Error) Error() string { return e.Code + ": " + e.Words }

func errorFor(code, card string, wait time.Duration) *Error {
	var w string
	switch code {
	case CodeNotConfigured:
		w = "Monobank is not set up for this family yet: the family's owner enters the monobank token and the card's last 4 digits on this module's page in the Family Hub."
	case CodeInvalidToken:
		w = "Monobank refuses the token. Make a new one at api.monobank.ua and enter it on this module's page in the Family Hub."
	case CodeInvalidCard:
		w = "The card is not set right: enter the card's last 4 digits on this module's page in the Family Hub."
	case CodeCardNotFound:
		w = "There is no card ending in " + card + " among the token owner's monobank accounts. Check the last 4 digits on this module's page in the Family Hub."
	case CodeAmbiguousCard:
		w = "More than one monobank card ends in " + card + "; this module cannot tell them apart."
	case CodeRateLimited:
		secs := int(wait.Round(time.Second) / time.Second)
		if secs < 1 {
			secs = 1
		}
		w = fmt.Sprintf("Monobank answers once a minute. Try again in %d seconds.", secs)
	default:
		code = CodeBankUnavailable
		w = "Monobank does not answer right now. Try again in a minute."
	}
	return &Error{Code: code, Words: w}
}

// Bank is the part of the monobank API the service uses.
type Bank interface {
	ClientInfo(ctx context.Context, token string) (bank.ClientInfo, error)
	Rates(ctx context.Context) ([]bank.Rate, error)
}

// Config is what the service needs.
type Config struct {
	Store store.Store
	Bank  Bank
	KEK   []byte
	Log   *slog.Logger
	Now   func() time.Time // time.Now by default
}

// Service serves every account.
type Service struct {
	store store.Store
	bank  Bank
	kek   []byte
	log   *slog.Logger
	now   func() time.Time
	zone  *time.Location
	rates rates
	usage usageCache

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New returns the service.
func New(cfg Config) (*Service, error) {
	if len(cfg.KEK) != vault.KeySize {
		return nil, errors.New("core: the KEK is 32 bytes")
	}
	zone, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		return nil, fmt.Errorf("core: load the time zone: %w", err)
	}
	s := &Service{store: cfg.Store, bank: cfg.Bank, kek: cfg.KEK, log: cfg.Log, now: cfg.Now, zone: zone,
		locks: map[string]*sync.Mutex{}}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s, nil
}

// lock serializes the work on one account: one process runs, so two requests never race to the bank.
func (s *Service) lock(account string) func() {
	s.mu.Lock()
	l, ok := s.locks[account]
	if !ok {
		l = &sync.Mutex{}
		s.locks[account] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Healthy checks the database.
func (s *Service) Healthy(ctx context.Context) error { return s.store.Ping(ctx) }

// load returns the account's record and its box; a new record (not stored yet) when there is none.
func (s *Service) load(ctx context.Context, account string) (store.Record, *vault.Box, error) {
	rec, err := s.store.Get(ctx, account)
	if errors.Is(err, store.ErrNotFound) {
		key := vault.NewDataKey()
		wrapped, err := vault.Wrap(s.kek, key, account)
		if err != nil {
			return store.Record{}, nil, err
		}
		box, err := vault.NewBox(key, account)
		return store.Record{Account: account, WrappedKey: wrapped}, box, err
	}
	if err != nil {
		return store.Record{}, nil, err
	}
	key, err := vault.Unwrap(s.kek, rec.WrappedKey, account)
	if err != nil {
		return store.Record{}, nil, err
	}
	box, err := vault.NewBox(key, account)
	return rec, box, err
}

func setupState(rec store.Record) contract.SetupState {
	return contract.SetupState{
		Fields:     map[string]bool{KeyToken: len(rec.Token) > 0, KeyCard: rec.Card != ""},
		Configured: rec.BankAccount != "",
		Error:      rec.SetupError,
	}
}

// Setup returns which fields of the account are set.
func (s *Service) Setup(ctx context.Context, account string) (contract.SetupState, error) {
	rec, err := s.store.Get(ctx, account)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return contract.SetupState{}, err
	}
	return setupState(rec), nil
}

// PutSetup changes the given fields ("" clears one) and, when the token and the card are both set, finds the
// card among the token owner's accounts once.
func (s *Service) PutSetup(ctx context.Context, account string, values map[string]string) (contract.SetupState, error) {
	for k := range values {
		if k != KeyToken && k != KeyCard {
			return contract.SetupState{}, ErrUnknownKey
		}
	}
	if len(values) == 0 {
		return s.Setup(ctx, account)
	}
	defer s.lock(account)()
	rec, box, err := s.load(ctx, account)
	if err != nil {
		return contract.SetupState{}, err
	}
	rec.SetupError = ""
	if v, ok := values[KeyToken]; ok {
		rec.Token = box.SealString(strings.TrimSpace(v), KeyToken)
	}
	if v, ok := values[KeyCard]; ok {
		rec.Card = ""
		if digits := onlyDigits(v); len(digits) >= 4 {
			rec.Card = digits[len(digits)-4:] // a full number is never kept
		} else if strings.TrimSpace(v) != "" {
			rec.SetupError = CodeInvalidCard
		}
	}
	// Another token or card: nothing of the old one is served any more.
	rec.BankAccount, rec.BankError = "", ""
	rec.Info.Data, rec.Info.At = nil, time.Time{}
	if rec.SetupError == "" && len(rec.Token) > 0 && rec.Card != "" {
		if err := s.resolve(ctx, &rec, box); err != nil {
			var e *Error
			if !errors.As(err, &e) {
				return contract.SetupState{}, err
			}
			rec.SetupError = e.Code
		}
	}
	if err := s.store.Put(ctx, rec); err != nil {
		return contract.SetupState{}, err
	}
	return setupState(rec), nil
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// resolve asks the bank for the accounts and records the one whose card ends in rec.Card. It caches the answer
// as the balance. A *Error is a failure to tell the person about.
func (s *Service) resolve(ctx context.Context, rec *store.Record, box *vault.Box) error {
	token, err := box.OpenString(rec.Token, KeyToken)
	if err != nil {
		return err
	}
	now := s.now()
	rec.Info.TriedAt = now
	info, err := s.bank.ClientInfo(ctx, token)
	if err != nil {
		return s.bankError(err, rec.Card)
	}
	var found []string
	for _, a := range info.Accounts {
		for _, pan := range a.MaskedPan {
			if strings.HasSuffix(pan, rec.Card) {
				found = append(found, a.ID)
				break
			}
		}
	}
	switch len(found) {
	case 0:
		return errorFor(CodeCardNotFound, rec.Card, 0)
	case 1:
	default:
		return errorFor(CodeAmbiguousCard, rec.Card, 0)
	}
	rec.BankAccount = found[0]
	return s.keep(rec, box, info, now)
}

// bankError turns a bank failure into a *Error; it logs the unexpected ones without personal data.
func (s *Service) bankError(err error, card string) *Error {
	switch {
	case errors.Is(err, bank.ErrToken):
		return errorFor(CodeInvalidToken, card, 0)
	case errors.Is(err, bank.ErrRateLimited):
		return errorFor(CodeRateLimited, card, bankInterval)
	default:
		s.log.Warn("monobank call failed", "err", err)
		return errorFor(CodeBankUnavailable, card, 0)
	}
}

// Status answers from what the module knows, never by asking the bank.
func (s *Service) Status(ctx context.Context, account string) contract.Status {
	if err := s.store.Ping(ctx); err != nil {
		return contract.Status{Detail: "the database does not answer"}
	}
	rec, err := s.store.Get(ctx, account)
	if err != nil {
		return contract.Status{Detail: "not set up"}
	}
	if rec.BankAccount == "" {
		d := "not set up"
		if rec.SetupError != "" {
			d = "setup failed: " + rec.SetupError
		}
		return contract.Status{Detail: d}
	}
	st := contract.Status{Configured: true, Healthy: true}
	switch rec.BankError {
	case "":
	case CodeInvalidToken, CodeCardNotFound:
		st.Healthy, st.Detail = false, rec.BankError
	default:
		st.Detail = "last bank call: " + rec.BankError
	}
	return st
}

// DeleteAccount removes everything of the account.
func (s *Service) DeleteAccount(ctx context.Context, account string) error {
	defer s.lock(account)()
	return s.store.Delete(ctx, account)
}

// usageTTL is how long a usage scan is served before the store is scanned again.
const usageTTL = 5 * time.Minute

// usageCache holds the last usage scan. Its mutex is held through a scan, so one runs at a time.
type usageCache struct {
	mu     sync.Mutex
	at     time.Time
	acc    map[string]int64
	shared int64
}

// Usage is the bytes the module keeps for each account and the bytes that belong to none (GET /hub/v1/usage),
// scanned at most every 5 minutes. A failed scan is not kept.
func (s *Service) Usage(ctx context.Context) (map[string]int64, int64, error) {
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	now := s.now()
	if !s.usage.at.IsZero() && now.Sub(s.usage.at) < usageTTL {
		return maps.Clone(s.usage.acc), s.usage.shared, nil
	}
	acc, shared, err := s.store.Usage(ctx)
	if err != nil {
		return nil, 0, err
	}
	s.usage.at, s.usage.acc, s.usage.shared = now, acc, shared
	return maps.Clone(acc), shared, nil
}
