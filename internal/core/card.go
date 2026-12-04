package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/devXpro/monobank/internal/bank"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

// timeLayout is how times are shown, in Europe/Warsaw.
const timeLayout = "2006-01-02 15:04"

// Balance is the card's balance. The złoty amounts are approximate: monobank's public rate.
type Balance struct {
	// Amounts are numbers with up to two decimals (JSON "number": the MCP output schema must not say "integer").
	Card        string   `json:"card"` // e.g. *1234
	CardType    string   `json:"card_type,omitempty"`
	BalancePLN  *float64 `json:"balance_pln,omitempty"`
	OwnFundsPLN *float64 `json:"own_funds_pln,omitempty"`
	Balance     float64  `json:"balance"`
	Currency    string   `json:"currency"`
	CreditLimit *float64 `json:"credit_limit,omitempty"`
	OwnFunds    *float64 `json:"own_funds,omitempty"` // the balance without the credit limit
	Rate        string   `json:"rate,omitempty"`      // e.g. "1 PLN ≈ 11.42 UAH (monobank, 2026-12-04 14:05)"
	AsOf        string   `json:"as_of"`
	Note        string   `json:"note,omitempty"`
}

// Balance returns the card's balance, also in złoty.
func (s *Service) Balance(ctx context.Context, account string) (Balance, error) {
	defer s.lock(account)()
	rec, box, err := s.load(ctx, account)
	if err != nil {
		return Balance{}, err
	}
	if len(rec.Token) == 0 || rec.Card == "" {
		return Balance{}, errorFor(CodeNotConfigured, "", 0)
	}
	info, note, err := s.info(ctx, &rec, box)
	if err != nil {
		return Balance{}, err
	}
	var acc *bank.Account
	for i := range info.Accounts {
		if info.Accounts[i].ID == rec.BankAccount {
			acc = &info.Accounts[i]
		}
	}
	if acc == nil {
		return Balance{}, errorFor(CodeCardNotFound, rec.Card, 0)
	}
	b := Balance{Card: "*" + rec.Card, CardType: acc.Type, Balance: Amount(acc.Balance).Number(),
		Currency: currencyName(acc.CurrencyCode), AsOf: rec.Info.At.In(s.zone).Format(timeLayout), Note: note}
	own := Amount(acc.Balance)
	if acc.CreditLimit > 0 {
		own = Amount(acc.Balance - acc.CreditLimit)
		limit, ownN := Amount(acc.CreditLimit).Number(), own.Number()
		b.CreditLimit, b.OwnFunds = &limit, &ownN
	}
	r, err := s.plnRate(ctx, acc.CurrencyCode)
	if err != nil {
		b.Note = strings.TrimSpace(b.Note + " The złoty rate is not available now, so the balance is only in " + b.Currency + ".")
		return b, nil
	}
	pln := r.toPLN(Amount(acc.Balance)).Number()
	b.BalancePLN, b.Rate = &pln, r.words
	if b.OwnFunds != nil {
		ownPLN := r.toPLN(own).Number()
		b.OwnFundsPLN = &ownPLN
	}
	return b, nil
}

// info returns the token owner's accounts: the cached answer when it is under a minute old, else a new one from
// the bank, else (the bank cannot be asked yet, or fails) the cached one with a note. When the setup failed for a
// passing reason (the bank was busy) it finds the card again first. It stores the record whenever it asked.
func (s *Service) info(ctx context.Context, rec *store.Record, box *vault.Box) (bank.ClientInfo, string, error) {
	var info bank.ClientInfo
	now := s.now()
	if rec.BankAccount != "" && rec.Info.Data != nil && now.Sub(rec.Info.At) < bankInterval {
		return info, "", s.unseal(box, rec.Info.Data, &info)
	}
	if rec.BankAccount == "" {
		switch rec.SetupError {
		case "", CodeRateLimited, CodeBankUnavailable:
		default:
			return info, "", errorFor(rec.SetupError, rec.Card, 0)
		}
	}
	if wait := bankInterval - now.Sub(rec.Info.TriedAt); wait > 0 {
		return s.stale(rec, box, errorFor(CodeRateLimited, rec.Card, wait))
	}

	var fail *Error
	if rec.BankAccount == "" {
		if err := s.resolve(ctx, rec, box); err != nil && !errors.As(err, &fail) {
			return info, "", err
		}
		rec.SetupError = ""
		if fail != nil {
			rec.SetupError = fail.Code
		}
	} else {
		token, err := box.OpenString(rec.Token, KeyToken)
		if err != nil {
			return info, "", err
		}
		rec.Info.TriedAt = now
		got, err := s.bank.ClientInfo(ctx, token)
		if err != nil {
			fail = s.bankError(err, rec.Card)
		} else if err := s.keep(rec, box, got, now); err != nil {
			return info, "", err
		}
	}
	rec.BankError = ""
	if fail != nil && rec.BankAccount != "" {
		rec.BankError = fail.Code
	}
	if err := s.store.Put(ctx, *rec); err != nil {
		return info, "", err
	}
	if fail != nil {
		return s.stale(rec, box, fail)
	}
	return info, "", s.unseal(box, rec.Info.Data, &info)
}

// stale serves the cached answer with a note when the bank failed for a passing reason; else the failure.
func (s *Service) stale(rec *store.Record, box *vault.Box, fail *Error) (bank.ClientInfo, string, error) {
	var info bank.ClientInfo
	if rec.BankAccount == "" || rec.Info.Data == nil || fail.Code == CodeInvalidToken {
		return info, "", fail
	}
	when := rec.Info.At.In(s.zone).Format(timeLayout)
	note := "Monobank does not answer right now; this is its last answer, from " + when + "."
	if fail.Code == CodeRateLimited {
		note = "Monobank answers once a minute; this is its answer from " + when + "."
	}
	return info, note, s.unseal(box, rec.Info.Data, &info)
}

func (s *Service) keep(rec *store.Record, box *vault.Box, info bank.ClientInfo, at time.Time) error {
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	rec.Info.Data, rec.Info.At = box.Seal(raw, "info"), at
	return nil
}

func (s *Service) unseal(box *vault.Box, sealed []byte, out *bank.ClientInfo) error {
	raw, err := box.Open(sealed, "info")
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
