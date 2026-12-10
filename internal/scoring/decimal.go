package scoring

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// ExactDecimal represents a finite decimal matching Python's decimal.Decimal
// for both infinite-precision rational comparison and exact __str__ formatting.
type ExactDecimal struct {
	Neg    bool
	Digits string // canonical coefficient digits (leading zeros stripped; "0" if zero)
	Exp    int    // base-10 exponent so value = (-1)^Neg * int(Digits) * 10^Exp
	Rat    *big.Rat
}

// ParseExactDecimal parses a decimal string (with optional sign, fraction, exponent)
// identically to Python's decimal.Decimal for finite numbers.
func ParseExactDecimal(raw string) (ExactDecimal, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ExactDecimal{}, errors.New("empty decimal")
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	mantissa := s
	exp := 0
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		var err error
		exp, err = strconv.Atoi(s[idx+1:])
		if err != nil {
			return ExactDecimal{}, fmt.Errorf("invalid decimal exponent %q: %w", raw, err)
		}
		mantissa = s[:idx]
	}
	intPart, fracPart, hasDot := strings.Cut(mantissa, ".")
	if hasDot && strings.Contains(fracPart, ".") {
		return ExactDecimal{}, fmt.Errorf("multiple decimal points in %q", raw)
	}
	if intPart == "" && fracPart == "" {
		return ExactDecimal{}, fmt.Errorf("missing digits in %q", raw)
	}
	if !allASCIIDigits(intPart) || !allASCIIDigits(fracPart) {
		return ExactDecimal{}, fmt.Errorf("non-digit character in %q", raw)
	}
	exp -= len(fracPart)
	combined := strings.TrimLeft(intPart+fracPart, "0")
	if combined == "" {
		combined = "0"
	}
	rat, err := decimalToRat(neg, combined, exp)
	if err != nil {
		return ExactDecimal{}, err
	}
	return ExactDecimal{Neg: neg, Digits: combined, Exp: exp, Rat: rat}, nil
}

// String formats d identically to Python's str(Decimal(...)).
func (d ExactDecimal) String() string {
	adjusted := d.Exp + len(d.Digits) - 1
	var b strings.Builder
	if d.Neg {
		b.WriteByte('-')
	}
	if d.Exp <= 0 && adjusted >= -6 {
		writeFixedDecimal(&b, d.Digits, d.Exp)
		return b.String()
	}
	if len(d.Digits) == 1 {
		b.WriteString(d.Digits)
	} else {
		b.WriteByte(d.Digits[0])
		b.WriteByte('.')
		b.WriteString(d.Digits[1:])
	}
	if adjusted >= 0 {
		b.WriteString("E+")
		b.WriteString(strconv.Itoa(adjusted))
	} else {
		b.WriteByte('E')
		b.WriteString(strconv.Itoa(adjusted))
	}
	return b.String()
}

func writeFixedDecimal(b *strings.Builder, digits string, exp int) {
	if exp == 0 {
		b.WriteString(digits)
		return
	}
	split := len(digits) + exp
	if split > 0 {
		b.WriteString(digits[:split])
		b.WriteByte('.')
		b.WriteString(digits[split:])
		return
	}
	b.WriteString("0.")
	for i := 0; i < -split; i++ {
		b.WriteByte('0')
	}
	b.WriteString(digits)
}

func decimalToRat(neg bool, digits string, exp int) (*big.Rat, error) {
	if exp > 100000 || exp < -100000 {
		return nil, fmt.Errorf("decimal exponent out of range: %d", exp)
	}
	num, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return nil, fmt.Errorf("invalid coefficient %q", digits)
	}
	if neg && num.Sign() != 0 {
		num.Neg(num)
	}
	den := big.NewInt(1)
	ten := big.NewInt(10)
	if exp > 0 {
		scale := new(big.Int).Exp(ten, big.NewInt(int64(exp)), nil)
		num.Mul(num, scale)
	} else if exp < 0 {
		den.Exp(ten, big.NewInt(int64(-exp)), nil)
	}
	return new(big.Rat).SetFrac(num, den), nil
}

func allASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// WithinTolerance checks expected - tol <= actual <= expected + tol where
// tol = max(absTol, relTol * |expected|) using exact rational arithmetic.
func WithinTolerance(actual, expected, absTol, relTol *big.Rat) bool {
	absExp := new(big.Rat).Abs(expected)
	relBound := new(big.Rat).Mul(relTol, absExp)
	tol := new(big.Rat).Set(absTol)
	if relBound.Cmp(tol) > 0 {
		tol.Set(relBound)
	}
	low := new(big.Rat).Sub(expected, tol)
	high := new(big.Rat).Add(expected, tol)
	return actual.Cmp(low) >= 0 && actual.Cmp(high) <= 0
}
