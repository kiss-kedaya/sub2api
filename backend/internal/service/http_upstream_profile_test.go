package service

import (
	"context"
	"testing"
)

func TestWithHTTPUpstreamProfile_DefaultKeepsContext(t *testing.T) {
	ctx := context.Background()
	got := WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileDefault)
	if got != ctx {
		t.Fatal("default profile should not wrap context")
	}
}

func TestWithHTTPUpstreamProfile_OpenAI(t *testing.T) {
	ctx := WithHTTPUpstreamProfile(context.TODO(), HTTPUpstreamProfileOpenAI)
	if profile := HTTPUpstreamProfileFromContext(ctx); profile != HTTPUpstreamProfileOpenAI {
		t.Fatalf("expected profile %q, got %q", HTTPUpstreamProfileOpenAI, profile)
	}
}

func TestWithHTTPUpstreamProfile_OpenAIHarvest(t *testing.T) {
	ctx := WithHTTPUpstreamProfile(context.TODO(), HTTPUpstreamProfileOpenAIHarvest)
	if profile := HTTPUpstreamProfileFromContext(ctx); profile != HTTPUpstreamProfileOpenAIHarvest {
		t.Fatalf("expected profile %q, got %q", HTTPUpstreamProfileOpenAIHarvest, profile)
	}
}

func TestWithHTTPUpstreamProfile_LongStream(t *testing.T) {
	ctx := WithHTTPUpstreamProfile(context.TODO(), HTTPUpstreamProfileLongStream)
	if profile := HTTPUpstreamProfileFromContext(ctx); profile != HTTPUpstreamProfileLongStream {
		t.Fatalf("expected profile %q, got %q", HTTPUpstreamProfileLongStream, profile)
	}
}

func TestWithHTTPUpstreamRedirectsDisabled(t *testing.T) {
	//nolint:staticcheck // Exercises the defensive nil-context fallback.
	ctx := WithHTTPUpstreamRedirectsDisabled(nil)
	if !HTTPUpstreamRedirectsDisabled(ctx) {
		t.Fatal("expected redirects to be disabled")
	}
	if HTTPUpstreamRedirectsDisabled(context.Background()) {
		t.Fatal("redirects should remain enabled by default")
	}
}

func TestWithHTTPUpstreamPublicHostsOnly(t *testing.T) {
	//nolint:staticcheck // Exercises the defensive nil-context fallback.
	ctx := WithHTTPUpstreamPublicHostsOnly(nil)
	if !HTTPUpstreamPublicHostsOnly(ctx) {
		t.Fatal("expected public-hosts-only marker to be set")
	}
	if HTTPUpstreamPublicHostsOnly(context.Background()) {
		t.Fatal("marker must be absent by default")
	}
	if HTTPUpstreamRedirectsDisabled(ctx) {
		t.Fatal("public-hosts-only must not disable redirects")
	}
}

func TestWithHTTPUpstreamProfile_OpenAIImages(t *testing.T) {
	ctx := WithHTTPUpstreamProfile(context.TODO(), HTTPUpstreamProfileOpenAIImages)
	if profile := HTTPUpstreamProfileFromContext(ctx); profile != HTTPUpstreamProfileOpenAIImages {
		t.Fatalf("expected profile %q, got %q", HTTPUpstreamProfileOpenAIImages, profile)
	}
}

func TestWithHTTPUpstreamRedirectsAllowed(t *testing.T) {
	//nolint:staticcheck // Exercises the defensive nil-context fallback.
	ctx := WithHTTPUpstreamRedirectsAllowed(nil)
	if !HTTPUpstreamRedirectsAllowed(ctx) {
		t.Fatal("expected redirects-allowed marker to be set")
	}
	if HTTPUpstreamRedirectsAllowed(context.Background()) {
		t.Fatal("redirects-allowed marker must be absent by default")
	}
}

func TestWithSelfOperatedAccountOutboundGuard(t *testing.T) {
	base := WithHTTPUpstreamRedirectsAllowed(context.Background())

	// Nil or main-site account (SubsiteID == nil) must not be altered.
	if got := WithSelfOperatedAccountOutboundGuard(base, nil); got != base {
		t.Fatal("nil account should not alter context")
	}
	mainAcc := &Account{ID: 1}
	if got := WithSelfOperatedAccountOutboundGuard(base, mainAcc); got != base {
		t.Fatal("main-site account should not be forced into public-only guard")
	}

	// Subsite self-operated account must force both PublicHostsOnly and RedirectsDisabled.
	subID := int64(42)
	subAcc := &Account{ID: 2, SubsiteID: &subID}
	guarded := WithSelfOperatedAccountOutboundGuard(base, subAcc)
	if !HTTPUpstreamPublicHostsOnly(guarded) {
		t.Fatal("self-operated account must enforce PublicHostsOnly")
	}
	if !HTTPUpstreamRedirectsDisabled(guarded) {
		t.Fatal("self-operated account must enforce RedirectsDisabled")
	}
}
