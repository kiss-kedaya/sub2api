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

func BenchmarkTextCleanAPIErrors(b *testing.B) {
	messages := []string{
		"rate limit exceeded; retry in 1.5 seconds (429)",
		"invalid_request_error: messages.0.content must be a string",
		"Your input exceeds the context window of this model. Please adjust your input and try again.",
		"内容存在安全风险，请修改后重试",
		"参数错误：messages 不能为空",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, m := range messages {
			if out := Text(m); out != m {
				b.Fatalf("unexpected redaction of %q -> %q", m, out)
			}
		}
	}
}

func BenchmarkHasVendorPromoBytesClean(b *testing.B) {
	payloads := [][]byte{
		[]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit reached for gpt-4o. Please retry after 2s."}}`),
		[]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.0.content.0.foo_unknown_field: Extra inputs are not permitted"}}`),
		[]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"内容存在安全风险，请修改后重试"}}`),
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, p := range payloads {
			if HasVendorPromoBytes(p) {
				b.Fatalf("unexpected vendor promo hit on clean payload: %s", p)
			}
		}
	}
}

func BenchmarkTextVendorPromoLeak(b *testing.B) {
	msg := "您的Key已作废，请加QQ群：123456789 或联系微信：relay_kf，TG群 t.me/bad_relay，前往官网 https://bad-relay.example 重新创建Key"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out := Text(msg); out == msg {
			b.Fatalf("expected promo redaction")
		}
	}
}
