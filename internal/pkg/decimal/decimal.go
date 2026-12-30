// Package decimal provides exact parsing, comparison and formatting helpers
// shared by persisted numeric metadata and runtime validation.
package decimal

import (
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var decimalPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

// Parse converts a finite decimal value to an exact rational number.
// Fractions such as "1/2" are intentionally rejected.
func Parse(value any) (*big.Rat, bool) {
	if number, ok := value.(*big.Rat); ok {
		if number == nil {
			return nil, false
		}
		return new(big.Rat).Set(number), true
	}
	text, ok := Text(value)
	if !ok || !decimalPattern.MatchString(text) {
		return nil, false
	}
	number, ok := new(big.Rat).SetString(text)
	return number, ok
}

// Text returns the finite decimal representation of a supported value.
func Text(value any) (string, bool) {
	switch typed := value.(type) {
	case json.Number:
		return strings.TrimSpace(typed.String()), true
	case string:
		return strings.TrimSpace(typed), true
	case []byte:
		return strings.TrimSpace(string(typed)), true
	case int:
		return strconv.Itoa(typed), true
	case int8:
		return strconv.FormatInt(int64(typed), 10), true
	case int16:
		return strconv.FormatInt(int64(typed), 10), true
	case int32:
		return strconv.FormatInt(int64(typed), 10), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case uint:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint8:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint16:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint32:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint64:
		return strconv.FormatUint(typed, 10), true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return "", false
		}
		return strconv.FormatFloat(typed, 'g', -1, 64), true
	case float32:
		if math.IsNaN(float64(typed)) || math.IsInf(float64(typed), 0) {
			return "", false
		}
		return strconv.FormatFloat(float64(typed), 'g', -1, 32), true
	default:
		return "", false
	}
}

// Compare compares two exact decimal values.
func Compare(left, right any) (int, bool) {
	leftNumber, leftOK := Parse(left)
	rightNumber, rightOK := Parse(right)
	if !leftOK || !rightOK {
		return 0, false
	}
	return leftNumber.Cmp(rightNumber), true
}

// Equal reports whether two values represent the same exact decimal number.
func Equal(left, right any) bool {
	comparison, ok := Compare(left, right)
	return ok && comparison == 0
}

// Normalize returns canonical decimal text without passing through float64.
func Normalize(value any) (string, bool) {
	number, ok := Parse(value)
	if !ok {
		return "", false
	}
	return format(number), true
}

// NormalizeValue recursively converts numeric metadata leaves to exact text.
// It is used for condition/action constants that must survive browser JSON.
func NormalizeValue(value any) any {
	switch typed := value.(type) {
	case json.Number, float64, float32, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		if text, ok := Normalize(typed); ok {
			return text
		}
		return value
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = NormalizeValue(item)
		}
		return result
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = NormalizeValue(item)
		}
		return result
	default:
		return value
	}
}

func format(value *big.Rat) string {
	if value.IsInt() {
		return value.Num().String()
	}
	denominator := new(big.Int).Set(value.Denom())
	twos, fives := 0, 0
	two := big.NewInt(2)
	five := big.NewInt(5)
	for new(big.Int).Mod(denominator, two).Sign() == 0 {
		denominator.Quo(denominator, two)
		twos++
	}
	for new(big.Int).Mod(denominator, five).Sign() == 0 {
		denominator.Quo(denominator, five)
		fives++
	}
	if denominator.Cmp(big.NewInt(1)) != 0 {
		const precision = 16
		scaled := new(big.Int).Mul(
			new(big.Int).Abs(value.Num()),
			new(big.Int).Exp(big.NewInt(10), big.NewInt(precision), nil),
		)
		scaled.Quo(scaled, value.Denom())
		text := scaled.String()
		if len(text) <= precision {
			text = strings.Repeat("0", precision-len(text)+1) + text
		}
		point := len(text) - precision
		result := strings.TrimRight(strings.TrimRight(
			text[:point]+"."+text[point:], "0",
		), ".")
		if result == "0" {
			return result
		}
		if value.Sign() < 0 {
			result = "-" + result
		}
		return result
	}
	digits := twos
	if fives > digits {
		digits = fives
	}
	scaled := new(big.Int).Mul(
		new(big.Int).Abs(value.Num()),
		new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil),
	)
	scaled.Quo(scaled, value.Denom())
	text := scaled.String()
	if len(text) <= digits {
		text = strings.Repeat("0", digits-len(text)+1) + text
	}
	point := len(text) - digits
	result := text[:point] + "." + text[point:]
	if value.Sign() < 0 {
		result = "-" + result
	}
	return result
}
