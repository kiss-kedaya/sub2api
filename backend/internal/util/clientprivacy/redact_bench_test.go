package clientprivacy

import "testing"

func BenchmarkTextSafeHeaderValues(b *testing.B) {
	headers := []string{
		"text/event-stream; charset=utf-8",
		"req_011CZ5x8mPqR9sTuVwXyZaBc",
		"2026-12-06T05:10:00Z",
		"1000",
		"application/json",
		"no-cache",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, h := range headers {
			if out := Text(h); out != h {
				b.Fatalf("unexpected redaction of %q -> %q", h, out)
			}
		}
	}
}
