package service

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAccountHeaderOverrideCache_ConcurrentRaceFree(t *testing.T) {
	acc := &Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			credKeyHeaderOverrideEnabled: true,
			credKeyHeaderOverrides: map[string]any{
				"X-Custom-Header": "alpha",
				"User-Agent":      "sub2api-test/1.0",
			},
		},
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				got := acc.GetHeaderOverrides()
				require.Equal(t, "alpha", got["x-custom-header"])
				require.Equal(t, "sub2api-test/1.0", got["user-agent"])
			}
		}()
	}
	wg.Wait()

	// Value copy after initialization must remain independent when Credentials map changes.
	copied := *acc
	copied.Credentials = map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"X-Custom-Header": "beta",
		},
	}
	require.Equal(t, "beta", copied.GetHeaderOverrides()["x-custom-header"])
}

func TestFilterAccountPtrsSupportingRequestedModel_ParityAndNoMutation(t *testing.T) {
	prepared := make([]*Account, 0, 12)
	for i := int64(1); i <= 12; i++ {
		var creds map[string]any
		switch {
		case i <= 4:
			creds = map[string]any{"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5"}}
		case i <= 8:
			creds = map[string]any{"model_mapping": map[string]any{"claude-opus-4-5": "claude-opus-4-5"}}
		default:
			creds = map[string]any{}
		}
		prepared = append(prepared, &Account{
			ID:          i,
			Name:        "acc-" + strconv.FormatInt(i, 10),
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: creds,
		})
	}
	prepared = prepareDecodedSnapshotAccounts(prepared)

	// Verify concurrent read-only filtering across goroutines causes zero data races
	// and never mutates the shared prepared slice or underlying *Account structs.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			model := "claude-sonnet-4-5"
			if worker%2 == 1 {
				model = "gpt-5.4"
			}
			for iter := 0; iter < 100; iter++ {
				ptrs := filterSchedulableAccountPtrsReadOnly(prepared)
				filteredPtrs, unsupPtrs := filterAccountPtrsSupportingRequestedModel(ptrs, model)

				vals := derefAccountsReadOnly(prepared)
				filteredVals, unsupVals := filterAccountsSupportingRequestedModel(vals, model)

				require.Equal(t, unsupVals, unsupPtrs)
				require.Len(t, filteredPtrs, len(filteredVals))
				for idx := range filteredPtrs {
					require.Equal(t, filteredVals[idx].ID, filteredPtrs[idx].ID)
					_ = filteredPtrs[idx].GetHeaderOverrides()
				}
			}
		}(g)
	}
	wg.Wait()

	// Ensure original prepared slice is completely intact.
	require.Len(t, prepared, 12)
	for i, acc := range prepared {
		require.Equal(t, int64(i+1), acc.ID)
	}
}

func BenchmarkSchedulerCandidateFilter_500Accounts(b *testing.B) {
	raw := make([]*Account, 500)
	for i := range raw {
		model := "claude-sonnet-4-5"
		if i%3 == 0 {
			model = "claude-opus-4-5"
		}
		raw[i] = &Account{
			ID:          int64(i + 1),
			Name:        "account-" + strconv.Itoa(i+1),
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    50,
			Concurrency: 10,
			Credentials: map[string]any{
				"model_mapping": map[string]any{model: model},
			},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}
	}
	prepared := prepareDecodedSnapshotAccounts(raw)
	ctx := context.Background()
	svc := &GatewayService{}

	b.Run("new_pointer_slice_lazy_map", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ptrs := filterSchedulableAccountPtrsReadOnly(prepared)
			filtered, _ := filterAccountPtrsSupportingRequestedModel(ptrs, "claude-sonnet-4-5")
			_ = svc.withWindowCostPrefetchPtrs(ctx, filtered)
			_ = svc.withRPMPrefetchPtrs(ctx, filtered)
			_, _ = findAccountPtrByID(filtered, 250)
		}
	})

	b.Run("legacy_value_copy_eager_map", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			vals := derefAccountsReadOnly(prepared)
			filtered, _ := filterAccountsSupportingRequestedModel(vals, "claude-sonnet-4-5")
			accountByID := make(map[int64]*Account, len(filtered))
			for j := range filtered {
				accountByID[filtered[j].ID] = &filtered[j]
			}
			_ = accountByID[250]
		}
	})
}
