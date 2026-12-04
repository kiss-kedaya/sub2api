package admin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSanitizeCSVCell(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"plain-text", "plain-text"},
		{"user@example.test", "user@example.test"},
		{"=CMD()", "'=CMD()"},
		{"+1+1", "'+1+1"},
		{"-SUM(A1:A2)", "'-SUM(A1:A2)"},
		{"@SUM(A1)", "'@SUM(A1)"},
		{"\t=1+1", "'\t=1+1"},
		{"\r=1+1", "'\r=1+1"},
		{"\n=1+1", "'\n=1+1"},
		{"   =HYPERLINK(\"http://x\")", "'   =HYPERLINK(\"http://x\")"},
		{"  normal spaced", "  normal spaced"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, SanitizeCSVCell(tc.in), "input=%q", tc.in)
	}
}
