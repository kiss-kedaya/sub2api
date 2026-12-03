package admin

import "strings"

// SanitizeCSVCell neutralizes spreadsheet formula injection (CSV/Excel/Calc)
// across admin, crypto, and subsite CSV exports without altering normal values.
func SanitizeCSVCell(value string) string {
	if value == "" {
		return ""
	}
	switch value[0] {
	case '\t', '\r', '\n', '=', '+', '-', '@':
		return "'" + value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}
