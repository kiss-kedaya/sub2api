package mode

import "testing"

func TestReviewWriteGateRequiresExplicitValidOptIn(t *testing.T) {
	for _, tc := range []struct {
		test, write        string
		isolated, readOnly bool
	}{
		{"", "", false, false}, {"false", "true", false, false},
		{"true", "", true, true}, {"true", "false", true, true},
		{"true", "malformed", true, true}, {"malformed", "true", true, true},
		{"true", "true", true, false}, {"1", "1", true, false},
	} {
		t.Run(tc.test+"/"+tc.write, func(t *testing.T) {
			t.Setenv("CRYPTO_ADMIN_TEST_MODE", tc.test)
			t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", tc.write)
			if TestInstance() != tc.isolated || ReadOnly() != tc.readOnly || (CheckWritable() != nil) != tc.readOnly {
				t.Fatal("unsafe effective review mode")
			}
		})
	}
}

func TestInstanceEnabledAndBackgroundJobsDisabled(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"", true},
		{"true", true},
		{"1", true},
		{"false", false},
		{"0", false},
		{"malformed", false},
	} {
		t.Run("instance_"+tc.raw, func(t *testing.T) {
			t.Setenv("CRYPTO_INSTANCE_ENABLED", tc.raw)
			if got := InstanceEnabled(); got != tc.want {
				t.Fatalf("InstanceEnabled(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "yes")
	if !BackgroundJobsDisabled() {
		t.Fatal("expected SUB2API_DISABLE_BACKGROUND_JOBS=yes to disable background jobs")
	}
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "false")
	if BackgroundJobsDisabled() {
		t.Fatal("expected background jobs enabled when test mode and env switch are false")
	}
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	if !BackgroundJobsDisabled() {
		t.Fatal("expected test mode to force BackgroundJobsDisabled=true")
	}
}
