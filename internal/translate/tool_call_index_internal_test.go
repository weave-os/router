package translate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

func TestParseIndexLiteral(t *testing.T) {
	for _, tc := range []struct {
		literal string
		want    int
		ok      bool
	}{
		{"0", 0, true},
		{"1", 1, true},
		{"42", 42, true},
		{"-0", 0, true},
		{"-1", -1, true},
		{"007", 7, true},
		{"1.0", 1, true},
		{"1.000", 1, true},
		{"1e2", 100, true},
		{"1E+2", 100, true},
		{"100e-2", 1, true},
		{"0.0", 0, true},
		{"0e999999999999999999999999", 0, true},
		{"2147483647", 2147483647, true},
		{"-2147483648", -2147483648, true},
		{"2." + strings.Repeat("0", 80), 2, true},

		{"0.9", 0, false},
		{"-0.5", 0, false},
		{"0.99999999999999999", 0, false},
		{"1.5e0", 0, false},
		{"15e-1", 0, false},
		{"2147483648", 0, false},
		{"-2147483649", 0, false},
		{"100000000000000000000", 0, false},
		{"1e10", 0, false},
		{"1e999999", 0, false},
		{"1e999999999999999999999999", 0, false},
		{"1e-999999999999999999999999", 0, false},
		{"0x1p10000000", 0, false},
		{"0x1e1", 0, false},
		{"0b101", 0, false},
		{"1p4", 0, false},
		{"1/2", 0, false},
		{"+1", 0, false},
		{" 1", 0, false},
		{"1 ", 0, false},
		{"1.", 0, false},
		{".5", 0, false},
		{"1e", 0, false},
		{"1e+", 0, false},
		{"-", 0, false},
		{"", 0, false},
		{"NaN", 0, false},
		{"Infinity", 0, false},
		{"call_time", 0, false},
	} {
		got, ok := parseIndexLiteral(tc.literal)
		assert.Equal(t, tc.ok, ok, "literal %q", tc.literal)
		if tc.ok {
			assert.Equal(t, tc.want, got, "literal %q", tc.literal)
		}
	}
}

func TestNumericIndexAcceptsOnlyNumbersAndNumericStrings(t *testing.T) {
	for _, tc := range []struct {
		json string
		want int
		ok   bool
	}{
		{`{"index":3}`, 3, true},
		{`{"index":"3"}`, 3, true},
		{`{"index":3.0}`, 3, true},
		{`{"index":"3.0"}`, 3, true},
		{`{"index":null}`, 0, false},
		{`{"index":true}`, 0, false},
		{`{"index":false}`, 0, false},
		{`{"index":[]}`, 0, false},
		{`{"index":{}}`, 0, false},
		{`{"index":0x1p10000000}`, 0, false},
		{`{}`, 0, false},
	} {
		got, ok := numericIndex(gjson.Get(tc.json, "index"))
		assert.Equal(t, tc.ok, ok, "json %s", tc.json)
		if tc.ok {
			assert.Equal(t, tc.want, got, "json %s", tc.json)
		}
	}
}

func TestParseIndexLiteralCostIsBoundedByLiteralLength(t *testing.T) {
	for _, literal := range []string{
		"0x1p10000000",
		"1e999999999999999999999999",
		"1e-999999999999999999999999",
		"9" + strings.Repeat("9", 4096) + "e-4096",
	} {
		allocs := testing.AllocsPerRun(20, func() { parseIndexLiteral(literal) })
		assert.LessOrEqual(t, allocs, 3.0, "literal of length %d", len(literal))
	}
}
