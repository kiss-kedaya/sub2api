package vendorstatus

import (
	"strconv"
	"strings"
)

// isNonCanonicalIPv4Host rejects shorthand/integer/octal/hex IPv4 literals
// (e.g. 2130706433, 127.1, 0x7f000001, 0177.0.0.1, 0xa9fea9fe) that bypass
// canonical net.ParseIP / netip.ParseAddr literal checks.
func isNonCanonicalIPv4Host(host string) bool {
	if host == "" {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if _, err := strconv.ParseUint(part, 0, 64); err == nil {
			continue
		}
		allDigits := true
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			return false
		}
	}
	return true
}
