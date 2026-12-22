package backend

import (
	"strconv"
	"strings"
)

// expClamp bounds a number's written exponent; past it, equality is
// approximate (see normalizeJSONNumber).
const expClamp = int64(1) << 62

// normalizeJSONNumber renders a JSON number (already validated by
// encoding/json) canonically (sign, digits without leading/trailing zeros,
// adjusted decimal exponent) so equal values compare byte-equal ("1e2" ==
// "100" == "100.0", "-0" == "0"; any zero is "0"), in time linear in the
// spelling, never the exponent. Digits never become a value, so cannot
// overflow; the exponent saturates at 1<<62 (checked before each multiply,
// so a 19+ digit exponent cannot wrap negative). Equality is exact except
// for two values whose exponents reach the clamp and differ only past it
// (documents are capped at 4 MiB; grok env values never approach that; see
// the fuzz oracle ceiling note).
func normalizeJSONNumber(s string) (string, bool) {
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	} else if strings.HasPrefix(s, "+") {
		return "", false
	}
	exp := int64(0)
	mant := s
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant = s[:i]
		e := s[i+1:]
		esign := int64(1)
		if strings.HasPrefix(e, "-") {
			esign, e = -1, e[1:]
		} else if strings.HasPrefix(e, "+") {
			e = e[1:]
		}
		var ev int64
		for _, c := range e {
			if c < '0' || c > '9' {
				return "", false
			}
			d := int64(c - '0')
			// Saturate before the multiply: ev can already be expClamp, and
			// expClamp*10 overflows int64 to a huge negative no later check
			// catches (1e46116860184273879040 would normalize as 1e-...).
			if ev > (expClamp-d)/10 {
				ev = expClamp
				break
			}
			ev = ev*10 + d
		}
		exp = esign * ev
	}
	intPart, fracPart, _ := strings.Cut(mant, ".")
	digits := intPart + fracPart
	pointPos := int64(len(intPart)) + exp
	lead := 0
	for lead < len(digits) && digits[lead] == '0' {
		lead++
	}
	if lead == len(digits) {
		return "0", true
	}
	pointPos -= int64(lead)
	digits = strings.TrimRight(digits[lead:], "0")
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(digits)
	b.WriteByte('e')
	b.WriteString(strconv.FormatInt(pointPos, 10))
	return b.String(), true
}
