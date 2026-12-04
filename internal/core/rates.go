package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devXpro/monobank/internal/bank"
)

// The public rates are the same for every family: one cache for the process.
const (
	ratesFresh = 15 * time.Minute // the bank refreshes them at most every 5 minutes
	ratesRetry = time.Minute      // a failed fetch is not retried sooner
	ratesStale = 24 * time.Hour   // an older answer is not used at all
)

const (
	codeUAH = 980
	codePLN = 985
)

// rates caches monobank's public rates as hryvnias per unit of each currency.
type rates struct {
	mu      sync.Mutex
	uah     map[int]float64
	at      time.Time
	triedAt time.Time
}

// plnRate converts amounts of a currency into złoty.
type plnRate struct {
	factor float64 // złoty per unit of the currency
	words  string
}

func (r plnRate) toPLN(a Amount) Amount {
	return Amount(float64(a)*r.factor + copysignHalf(float64(a)))
}

func copysignHalf(x float64) float64 {
	if x < 0 {
		return -0.5
	}
	return 0.5
}

// plnRate returns how many złoty one unit of the currency is worth, by monobank's public rate.
func (s *Service) plnRate(ctx context.Context, currency int) (plnRate, error) {
	if currency == codePLN {
		return plnRate{factor: 1}, nil
	}
	uah, at, err := s.rates.get(ctx, s.bank, s.now())
	if err != nil {
		return plnRate{}, err
	}
	pln, cur := uah[codePLN], uah[currency]
	if pln <= 0 || cur <= 0 {
		return plnRate{}, errors.New("core: no rate for the currency")
	}
	words := fmt.Sprintf("1 PLN ≈ %.2f UAH (monobank, %s)", pln, at.In(s.zone).Format(timeLayout))
	if currency != codeUAH {
		words = fmt.Sprintf("1 %s ≈ %.2f PLN (monobank, %s)", currencyName(currency), cur/pln, at.In(s.zone).Format(timeLayout))
	}
	return plnRate{factor: cur / pln, words: words}, nil
}

func (r *rates) get(ctx context.Context, b Bank, now time.Time) (map[int]float64, time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.uah != nil && now.Sub(r.at) < ratesFresh {
		return r.uah, r.at, nil
	}
	if now.Sub(r.triedAt) >= ratesRetry {
		r.triedAt = now
		list, err := b.Rates(ctx)
		if err == nil {
			if m := toUAH(list); len(m) > 1 {
				r.uah, r.at = m, now
				return r.uah, r.at, nil
			}
		}
	}
	if r.uah != nil && now.Sub(r.at) < ratesStale {
		return r.uah, r.at, nil
	}
	return nil, time.Time{}, errors.New("core: the rates are not available")
}

// toUAH keeps the pairs priced in hryvnias: rateCross, else the middle of buy and sell.
func toUAH(list []bank.Rate) map[int]float64 {
	m := map[int]float64{codeUAH: 1}
	for _, r := range list {
		if r.CodeB != codeUAH {
			continue
		}
		v := r.RateCross
		if v <= 0 && r.RateBuy > 0 && r.RateSell > 0 {
			v = (r.RateBuy + r.RateSell) / 2
		}
		if v > 0 {
			m[r.CodeA] = v
		}
	}
	return m
}
