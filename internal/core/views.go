package core

import (
	"strconv"
)

// Amount is money in minor units (kopecks, grosze).
type Amount int64

// Number is the amount in major units, e.g. 1140.57: what the tool answers.
func (a Amount) Number() float64 { return float64(a) / 100 }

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

var currencies = map[int]string{
	980: "UAH", 985: "PLN", 840: "USD", 978: "EUR", 826: "GBP", 203: "CZK", 756: "CHF",
}

func currencyName(code int) string {
	if n, ok := currencies[code]; ok {
		return n
	}
	return "ISO 4217 " + strconv.Itoa(code)
}
