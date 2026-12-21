package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestToSubsiteSelfOperatedGroupDTO_IncludesSortOrder(t *testing.T) {
	subID := int64(12)
	grp := &service.Group{
		ID:                        88,
		Name:                      "Self Opus",
		Platform:                  service.PlatformAnthropic,
		SubsiteID:                 &subID,
		SortOrder:                 42,
		AutoPriorityByRateEnabled: true,
	}
	dto := toSubsiteSelfOperatedGroupDTO(grp, false)
	require.Equal(t, 42, dto.SortOrder)
	require.True(t, dto.AutoPriorityByRateEnabled)
}
