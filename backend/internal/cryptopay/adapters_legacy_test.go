package cryptopay

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/stretchr/testify/require"
)

type stubLegacyLookupStore struct {
	byAddr map[string]*addresses.Assignment
}

func (s *stubLegacyLookupStore) MaxDerivationIndex(context.Context) (int64, error) { return 0, nil }
func (s *stubLegacyLookupStore) InsertPoolBatch(context.Context, string, int64, []string) error {
	return nil
}
func (s *stubLegacyLookupStore) FreePoolCount(context.Context, string) (int64, error) { return 0, nil }
func (s *stubLegacyLookupStore) ExistingAssignment(context.Context, int64, string) (*addresses.Assignment, error) {
	return nil, nil
}
func (s *stubLegacyLookupStore) AssignFromPool(context.Context, int64, string) (*addresses.Assignment, error) {
	return nil, nil
}
func (s *stubLegacyLookupStore) ListByUser(context.Context, int64) ([]addresses.Assignment, error) {
	return nil, nil
}
func (s *stubLegacyLookupStore) SetStatus(context.Context, int64, string) error { return nil }
func (s *stubLegacyLookupStore) ActiveAddresses(context.Context, string) ([]string, error) {
	return nil, nil
}
func (s *stubLegacyLookupStore) LookupByFamily(_ context.Context, _ string, address string) (*addresses.Assignment, error) {
	return s.byAddr[address], nil
}
func (s *stubLegacyLookupStore) AdminList(context.Context, int64, string, int, int, string, string) ([]addresses.AdminRow, int64, error) {
	return nil, 0, nil
}
func (s *stubLegacyLookupStore) AdminSummary(context.Context, int64, string) (*addresses.AdminSummary, error) {
	return &addresses.AdminSummary{}, nil
}

func TestAddressResolverCreditsLegacyAndActiveButBlocksDisabled(t *testing.T) {
	store := &stubLegacyLookupStore{
		byAddr: map[string]*addresses.Assignment{
			"0xactive":   {ID: 1, UserID: 100, Family: addresses.FamilyEVM, Address: "0xactive", Status: addresses.AddressStatusActive},
			"0xlegacy":   {ID: 2, UserID: 100, Family: addresses.FamilyEVM, Address: "0xlegacy", Status: addresses.AddressStatusLegacy},
			"0xdisabled": {ID: 3, UserID: 100, Family: addresses.FamilyEVM, Address: "0xdisabled", Status: addresses.AddressStatusDisabled},
			"0xpool":     {ID: 4, UserID: 0, Family: addresses.FamilyEVM, Address: "0xpool", Status: "pool"},
		},
	}
	res := newAddressResolver(addresses.NewService(store, nil))

	uid, ours, err := res.ResolveDeposit(context.Background(), "bsc", "0xactive")
	require.NoError(t, err)
	require.True(t, ours)
	require.Equal(t, int64(100), uid)

	uid, ours, err = res.ResolveDeposit(context.Background(), "bsc", "0xlegacy")
	require.NoError(t, err)
	require.True(t, ours)
	require.Equal(t, int64(100), uid, "retired Mode 1 legacy address must auto-credit owning user")

	uid, ours, err = res.ResolveDeposit(context.Background(), "bsc", "0xdisabled")
	require.NoError(t, err)
	require.True(t, ours)
	require.Equal(t, int64(0), uid, "admin-disabled address must remain non-creditable")

	uid, ours, err = res.ResolveDeposit(context.Background(), "bsc", "0xpool")
	require.NoError(t, err)
	require.True(t, ours)
	require.Equal(t, int64(0), uid)

	uid, ours, err = res.ResolveDeposit(context.Background(), "bsc", "0xunknown")
	require.NoError(t, err)
	require.False(t, ours)
	require.Equal(t, int64(0), uid)
}

func TestCryptoConfigPatchPreservesAutoRotateLegacyWhenOmitted(t *testing.T) {
	tr := true
	fl := false
	base := CryptoConfig{
		EVMForwarder: &EVMForwarderConfig{
			Enabled:          true,
			AutoRotateLegacy: &tr,
			Treasury:         "0xf897d1a233b3854cd1634ad2bba9d9b0c0a452c2",
			InitCodeHash:     "0x2443c97eef8fad8cc9fc65067ef038cc6f0c2480787313b4d0f78921eef4983c",
		},
	}

	// Admin UI save omitting auto_rotate_legacy must preserve true.
	omittedPatch := CryptoConfigPatch{
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     base.EVMForwarder.Treasury,
			InitCodeHash: base.EVMForwarder.InitCodeHash,
		},
	}
	applied := omittedPatch.Apply(base)
	require.True(t, applied.EVMForwarder.AutoRotateLegacyEnabled())

	// Explicit false must override to false without mutating base.
	explicitOff := CryptoConfigPatch{
		EVMForwarder: &EVMForwarderConfig{
			Enabled:          true,
			AutoRotateLegacy: &fl,
			Treasury:         base.EVMForwarder.Treasury,
			InitCodeHash:     base.EVMForwarder.InitCodeHash,
		},
	}
	appliedOff := explicitOff.Apply(base)
	require.False(t, appliedOff.EVMForwarder.AutoRotateLegacyEnabled())
	require.True(t, base.EVMForwarder.AutoRotateLegacyEnabled())
}
