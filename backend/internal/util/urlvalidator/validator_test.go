package urlvalidator

import "testing"

func TestValidateURLFormat(t *testing.T) {
	if _, err := ValidateURLFormat("", false); err == nil {
		t.Fatalf("expected empty url to fail")
	}
	if _, err := ValidateURLFormat("://bad", false); err == nil {
		t.Fatalf("expected invalid url to fail")
	}
	if _, err := ValidateURLFormat("http://example.com", false); err == nil {
		t.Fatalf("expected http to fail when allow_insecure_http is false")
	}
	if _, err := ValidateURLFormat("https://example.com", false); err != nil {
		t.Fatalf("expected https to pass, got %v", err)
	}
	if _, err := ValidateURLFormat("http://example.com", true); err != nil {
		t.Fatalf("expected http to pass when allow_insecure_http is true, got %v", err)
	}
	if _, err := ValidateURLFormat("https://example.com:bad", true); err == nil {
		t.Fatalf("expected invalid port to fail")
	}

	// 验证末尾斜杠被移除
	normalized, err := ValidateURLFormat("https://example.com/", false)
	if err != nil {
		t.Fatalf("expected trailing slash url to pass, got %v", err)
	}
	if normalized != "https://example.com" {
		t.Fatalf("expected trailing slash to be removed, got %s", normalized)
	}

	// 验证多个末尾斜杠被移除
	normalized, err = ValidateURLFormat("https://example.com///", false)
	if err != nil {
		t.Fatalf("expected multiple trailing slashes to pass, got %v", err)
	}
	if normalized != "https://example.com" {
		t.Fatalf("expected all trailing slashes to be removed, got %s", normalized)
	}

	// 验证带路径的 URL 末尾斜杠被移除
	normalized, err = ValidateURLFormat("https://example.com/api/v1/", false)
	if err != nil {
		t.Fatalf("expected trailing slash url with path to pass, got %v", err)
	}
	if normalized != "https://example.com/api/v1" {
		t.Fatalf("expected trailing slash to be removed from path, got %s", normalized)
	}
}

func TestValidateHTTPURL(t *testing.T) {
	if _, err := ValidateHTTPURL("http://example.com", false, ValidationOptions{}); err == nil {
		t.Fatalf("expected http to fail when allow_insecure_http is false")
	}
	if _, err := ValidateHTTPURL("http://example.com", true, ValidationOptions{}); err != nil {
		t.Fatalf("expected http to pass when allow_insecure_http is true, got %v", err)
	}
	if _, err := ValidateHTTPURL("https://example.com", false, ValidationOptions{RequireAllowlist: true}); err == nil {
		t.Fatalf("expected require allowlist to fail when empty")
	}
	if _, err := ValidateHTTPURL("https://example.com", false, ValidationOptions{AllowedHosts: []string{"api.example.com"}}); err == nil {
		t.Fatalf("expected host not in allowlist to fail")
	}
	if _, err := ValidateHTTPURL("https://api.example.com", false, ValidationOptions{AllowedHosts: []string{"api.example.com"}}); err != nil {
		t.Fatalf("expected allowlisted host to pass, got %v", err)
	}
	if _, err := ValidateHTTPURL("https://sub.api.example.com", false, ValidationOptions{AllowedHosts: []string{"*.example.com"}}); err != nil {
		t.Fatalf("expected wildcard allowlist to pass, got %v", err)
	}
	if _, err := ValidateHTTPURL("https://localhost", false, ValidationOptions{AllowPrivate: false}); err == nil {
		t.Fatalf("expected localhost to be blocked when allow_private_hosts is false")
	}
}

func TestIsBlockedHost(t *testing.T) {
	for _, host := range []string{
		"localhost", "LOCALHOST", "localhost.", "foo.localhost", "foo.localhost.", " 127.0.0.1 ",
		"127.0.0.1", "127.0.0.1.", "8.8.8.8.", "127.1", "2130706433", "0xa9fea9fe", "0177.0.0.1", "127.00.00.01",
		"100.100.100.200", "198.18.0.1", "::1", "10.0.0.5", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "0.0.0.0", "::", "fe80::1", "fc00::1", "::ffff:127.0.0.1",
	} {
		if !IsBlockedHost(host) {
			t.Fatalf("expected %q to be blocked", host)
		}
	}
	for _, host := range []string{"example.com", "example.com.", "cdn.example.com", "93.184.216.34", "8.8.8.8", "2606:4700:4700::1111", ""} {
		if IsBlockedHost(host) {
			t.Fatalf("expected %q to be allowed", host)
		}
	}
}

func TestValidateHTTPURL_RejectsControlCharsBackslashAndNonCanonicalIPs(t *testing.T) {
	badURLs := []string{
		"https://example.com/\nfoo",
		"https://example.com/\rfoo",
		"https://example.com/\tfoo",
		"https://example.com/\x00foo",
		"https://example.com/\x7ffoo",
		`https://example.com\@127.0.0.1`,
		`https://example.com/a\b`,
		"https://127.1/v1",
		"https://2130706433/v1",
		"https://0xa9fea9fe/latest/meta-data",
		"https://0177.0.0.1/v1",
		"https://127.00.00.01/v1",
		"https://127.0.0.1./v1",
		"https://8.8.8.8./v1",
		"https://localhost./v1",
		"https://100.100.100.200/v1",
		"https://198.18.0.1/v1",
	}
	for _, raw := range badURLs {
		if _, err := ValidateHTTPSURL(raw, ValidationOptions{AllowPrivate: false}); err == nil {
			t.Fatalf("expected %q to be rejected by ValidateHTTPSURL", raw)
		}
	}
	for _, raw := range []string{
		"https://example.com/\nfoo",
		"https://example.com/\x7ffoo",
		`https://example.com\@127.0.0.1`,
	} {
		if _, err := ValidateURLFormat(raw, true); err == nil {
			t.Fatalf("expected %q to be rejected by ValidateURLFormat", raw)
		}
	}
}

func TestIsNonCanonicalIPv4Host(t *testing.T) {
	for _, host := range []string{
		"127.1",
		"10.1.2",
		"2130706433",
		"0x7f000001",
		"0xa9fea9fe",
		"0X7F.0.0.1",
		"0177.0.0.1",
		"127.00.00.01",
		"0b1111111.0.0.1",
		"0o177.0.0.1",
		"127.0.0.1.",
		"8.8.8.8.",
		" 127.1 ",
	} {
		if !IsNonCanonicalIPv4Host(host) {
			t.Fatalf("expected IsNonCanonicalIPv4Host(%q) == true", host)
		}
	}
	for _, host := range []string{
		"",
		"   ",
		".",
		"8.8.8.8",
		"127.0.0.1",
		"::1",
		"2606:4700:4700::1111",
		"example.com",
		"127.example.com",
		"1.2.3.4.5",
		"127..1",
		"0x",
	} {
		if IsNonCanonicalIPv4Host(host) {
			t.Fatalf("expected IsNonCanonicalIPv4Host(%q) == false", host)
		}
	}
}

func TestNormalizePublicDomain(t *testing.T) {
	got, err := NormalizePublicDomain("  API.Sub-Site.Example.COM. ")
	if err != nil || got != "api.sub-site.example.com" {
		t.Fatalf("unexpected result: (%q, %v)", got, err)
	}
	idn, err := NormalizePublicDomain("测试.example.com")
	if err != nil || idn == "" || idn == "测试.example.com" {
		t.Fatalf("expected punycode IDN, got (%q, %v)", idn, err)
	}
	for _, bad := range []string{
		"",
		"localhost",
		"foo.localhost",
		"api.internal",
		"app.local",
		"*.example.com",
		"https://sub.example.com",
		"sub.example.com:443",
		"sub.example.com/path",
		"sub.example.com\r\n",
		"sub\\example.com",
		"127.0.0.1",
		"8.8.8.8",
		"::1",
		"127.1",
		"2130706433",
		"0x7f000001",
		"0177.0.0.1",
		"0xa9fea9fe",
		"-bad.example.com",
		"bad-.example.com",
	} {
		if _, err := NormalizePublicDomain(bad); err == nil {
			t.Fatalf("expected NormalizePublicDomain(%q) to fail", bad)
		}
	}
}
