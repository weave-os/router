package translate

import (
	"math"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

const exponentSaturation = int64(1) << 40

func numericIndex(field gjson.Result) (int, bool) {
	switch field.Type {
	case gjson.Number:
		return parseIndexLiteral(field.Raw)
	case gjson.String:
		return parseIndexLiteral(field.Str)
	case gjson.Null, gjson.False, gjson.True, gjson.JSON:
	}
	return 0, false
}

func parseIndexLiteral(s string) (int, bool) {
	negative, digits, exponent, ok := scanDecimalLiteral(s)
	if !ok {
		return 0, false
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0, true
	}
	trimmed := strings.TrimRight(digits, "0")
	exponent += int64(len(digits) - len(trimmed))
	if exponent < 0 || int64(len(trimmed))+exponent > 10 {
		return 0, false
	}
	value, err := strconv.ParseInt(trimmed+strings.Repeat("0", int(exponent)), 10, 64)
	if err != nil {
		return 0, false
	}
	if negative {
		value = -value
	}
	if value < math.MinInt32 || value > math.MaxInt32 {
		return 0, false
	}
	return int(value), true
}

func scanDecimalLiteral(s string) (negative bool, digits string, exponent int64, ok bool) {
	i := 0
	if i < len(s) && s[i] == '-' {
		negative = true
		i++
	}
	intEnd := scanDigits(s, i)
	if intEnd == i {
		return false, "", 0, false
	}
	digits = s[i:intEnd]
	i = intEnd
	if i < len(s) && s[i] == '.' {
		fracEnd := scanDigits(s, i+1)
		if fracEnd == i+1 {
			return false, "", 0, false
		}
		digits += s[i+1 : fracEnd]
		exponent = -int64(fracEnd - i - 1)
		i = fracEnd
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		power, end, valid := scanExponent(s, i+1)
		if !valid {
			return false, "", 0, false
		}
		exponent += power
		i = end
	}
	return negative, digits, exponent, i == len(s)
}

func scanExponent(s string, i int) (int64, int, bool) {
	sign := int64(1)
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		if s[i] == '-' {
			sign = -1
		}
		i++
	}
	end := scanDigits(s, i)
	if end == i {
		return 0, 0, false
	}
	var power int64
	for _, c := range s[i:end] {
		power = min(power*10+int64(c-'0'), exponentSaturation)
	}
	return sign * power, end, true
}

func scanDigits(s string, i int) int {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}
