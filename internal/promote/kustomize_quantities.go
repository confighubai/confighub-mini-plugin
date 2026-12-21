package promote

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// samePodQuantity compares only the Kubernetes ResourceLists in a pod
// template. The API writes quantities in canonical form, so 0.5 and 500m
// describe the same CPU limit. Environment variables and labels stay text.
func samePodQuantity(path string, want, live any) bool {
	relative, ok := strings.CutPrefix(path, "spec.template.spec.")
	if !ok {
		return false
	}
	parts := strings.Split(relative, ".")
	if len(parts) == 4 {
		switch parts[0] {
		case "containers", "initContainers", "ephemeralContainers":
			parts = parts[2:]
		}
	}
	if len(parts) != 2 || parts[0] != "resources" || (parts[1] != "limits" && parts[1] != "requests") {
		return false
	}
	a, okA := quantityValue(scalarText(want))
	b, okB := quantityValue(scalarText(live))
	return okA && okB && a.Cmp(b) == 0
}

// The suffixes a Kubernetes quantity may end with, and the power of ten or of
// two each stands for.
var (
	decimalSuffixes = map[string]int{"n": -9, "u": -6, "m": -3, "": 0, "k": 3, "M": 6, "G": 9, "T": 12, "P": 15, "E": 18}
	binarySuffixes  = map[string]uint{"Ki": 10, "Mi": 20, "Gi": 30, "Ti": 40, "Pi": 50, "Ei": 60}
)

// quantityValue reads a Kubernetes resource quantity, such as 500m, 0.5, 1Gi
// or 1e3, as the API server does: the exact value, with any part smaller than
// a billionth rounded away from zero, and a binary quantity held to the
// largest 64-bit integer. Done here rather than with the Kubernetes library:
// importing it links its package initialization, and the CBOR and JSON
// libraries that brings, into the plugin's program, about 240 KB compressed,
// though the plugin never compares a pod template.
func quantityValue(s string) (*big.Rat, bool) {
	if s == "" {
		return nil, false
	}
	i := 0
	negative := false
	if s[0] == '+' || s[0] == '-' {
		negative = s[0] == '-'
		i++
	}
	digits := func() string {
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return s[start:i]
	}
	whole := digits()
	fraction := ""
	if i < len(s) && s[i] == '.' {
		i++
		fraction = digits()
	}
	mantissa, ok := new(big.Int).SetString("0"+whole+fraction, 10)
	if !ok {
		return nil, false
	}
	value := new(big.Rat).SetFrac(mantissa, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(fraction))), nil))
	suffix := s[i:]
	binary := false
	if shift, ok := binarySuffixes[suffix]; ok {
		binary = true
		value.Mul(value, new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), shift)))
	} else {
		exponent, ok := decimalSuffixes[suffix]
		if !ok {
			if len(suffix) < 2 || (suffix[0] != 'e' && suffix[0] != 'E') {
				return nil, false
			}
			e, err := strconv.ParseInt(suffix[1:], 10, 32)
			if err != nil {
				return nil, false
			}
			exponent = int(e)
		}
		power := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exponent, -exponent))), nil))
		if exponent < 0 {
			value.Quo(value, power)
		} else {
			value.Mul(value, power)
		}
	}
	if value.Sign() != 0 {
		billion := big.NewInt(1e9)
		scaled := new(big.Int).Mul(value.Num(), billion)
		quotient, remainder := new(big.Int).QuoRem(scaled, value.Denom(), new(big.Int))
		if remainder.Sign() != 0 {
			quotient.Add(quotient, big.NewInt(1))
		}
		value.SetFrac(quotient, billion)
	}
	if limit := new(big.Rat).SetInt64(math.MaxInt64); binary && value.Cmp(limit) > 0 {
		value = limit
	}
	if negative {
		value.Neg(value)
	}
	return value, true
}
