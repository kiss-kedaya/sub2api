package service

import (
	"github.com/Wei-Shaw/sub2api/internal/service/vendorstatus"
)

// Vertical subpackage compatibility aliases: all official vendor status
// aggregation, SWR caching, and SSRF-safe outbound probing logic lives in
// internal/service/vendorstatus while preserving 100% source compatibility for
// existing callers in handler, wire, and sibling services.
const (
	VendorCategoryOverseas = vendorstatus.VendorCategoryOverseas
	VendorCategoryDomestic = vendorstatus.VendorCategoryDomestic
	VendorCategoryGateway  = vendorstatus.VendorCategoryGateway

	VendorProbeStatuspageV2    = vendorstatus.VendorProbeStatuspageV2
	VendorProbeGoogleIncidents = vendorstatus.VendorProbeGoogleIncidents
	VendorProbeLinkOnly        = vendorstatus.VendorProbeLinkOnly

	VendorStatusOperational = vendorstatus.VendorStatusOperational
	VendorStatusDegraded    = vendorstatus.VendorStatusDegraded
	VendorStatusOutage      = vendorstatus.VendorStatusOutage
	VendorStatusMaintenance = vendorstatus.VendorStatusMaintenance
	VendorStatusUnknown     = vendorstatus.VendorStatusUnknown
)

type (
	VendorStatusCategory      = vendorstatus.VendorStatusCategory
	VendorStatusProbeMode     = vendorstatus.VendorStatusProbeMode
	VendorHealthStatus        = vendorstatus.VendorHealthStatus
	VendorStatusSnapshotCache = vendorstatus.VendorStatusSnapshotCache
	VendorStatusSource        = vendorstatus.VendorStatusSource
	VendorStatusItem          = vendorstatus.VendorStatusItem
	VendorStatusSnapshot      = vendorstatus.VendorStatusSnapshot
	VendorStatusService       = vendorstatus.VendorStatusService
)

// DefaultVendorStatusSources delegates to vendorstatus.DefaultVendorStatusSources.
func DefaultVendorStatusSources() []VendorStatusSource {
	return vendorstatus.DefaultVendorStatusSources()
}

// NewVendorStatusService delegates to vendorstatus.NewVendorStatusService.
func NewVendorStatusService(sharedCache VendorStatusSnapshotCache) *VendorStatusService {
	return vendorstatus.NewVendorStatusService(sharedCache)
}
