//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVendorStatusServiceCompatAliases(t *testing.T) {
	sources := DefaultVendorStatusSources()
	require.Len(t, sources, 15)
	require.Equal(t, VendorCategoryOverseas, sources[0].Category)
	require.Equal(t, VendorProbeStatuspageV2, sources[0].ProbeMode)

	svc := NewVendorStatusService(nil)
	require.NotNil(t, svc)
	svc.Stop()
}
