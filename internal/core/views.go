package core

import (
	"strconv"
)

// Amount is money in minor units (kopecks, grosze); in JSON a number with two decimals, e.g. -12.30.
type Amount int64

func (a Amount) String() string {
	sign, v := "", int64(a)
	if v < 0 {
		sign, v = "-", -v
	}
	cents := strconv.FormatInt(v%100, 10)
	if len(cents) == 1 {
		cents = "0" + cents
	}
	return sign + strconv.FormatInt(v/100, 10) + "." + cents
}

// MarshalJSON writes the amount as a JSON number.
func (a Amount) MarshalJSON() ([]byte, error) { return []byte(a.String()), nil }

var currencies = map[int]string{
	980: "UAH", 985: "PLN", 840: "USD", 978: "EUR", 826: "GBP", 203: "CZK", 756: "CHF",
}

func currencyName(code int) string {
	if n, ok := currencies[code]; ok {
		return n
	}
	return "ISO 4217 " + strconv.Itoa(code)
}
