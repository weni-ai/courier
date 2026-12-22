package telephony

import (
	"strings"

	"github.com/nyaruka/phonenumbers"
)

const tphChannelListCap = 2000

func onlyDigits(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// canon returns an E.164 string normalized for comparison.
// Brazilian mobile numbers stored or dialed without the 9th digit pick it up.
func canon(e164 string) string {
	digits := onlyDigits(e164)
	if digits == "" {
		return ""
	}
	if strings.HasPrefix(digits, "55") && len(digits) == 12 {
		nsn := digits[2:]
		if len(nsn) == 10 {
			rest := nsn[2:]
			if rest[0] >= '6' && rest[0] <= '9' {
				digits = "55" + nsn[:2] + "9" + rest
			}
		}
	}
	return "+" + digits
}

func parseE164(input, region string) string {
	if input == "" {
		return ""
	}
	num, err := phonenumbers.Parse(input, region)
	if err != nil {
		return ""
	}
	return phonenumbers.Format(num, phonenumbers.E164)
}

// dialInterpretations returns the E.164 candidates that raw can mean in region.
func dialInterpretations(raw, region string) []string {
	seen := make(map[string]struct{}, 8)
	out := make([]string, 0, 8)
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	digits := onlyDigits(raw)
	add(parseE164(raw, region))
	if digits != "" {
		add(parseE164("+"+digits, region))
	}
	if strings.HasPrefix(digits, "00") {
		add(parseE164("+"+digits[2:], region))
	}
	if region != "" {
		add(parseE164(digits, region))
		if region == "BR" && strings.HasPrefix(digits, "0") && (len(digits) == 13 || len(digits) == 14) {
			add(parseE164(digits[3:], region))
		}
	}
	return out
}

// matchDID reports whether the dialed raw number designates the channel.
func matchDID(channelAddress, region, raw string) bool {
	want := canon(channelAddress)
	if want == "" {
		return false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	for _, c := range dialInterpretations(raw, region) {
		if canon(c) == want {
			return true
		}
	}
	return false
}
