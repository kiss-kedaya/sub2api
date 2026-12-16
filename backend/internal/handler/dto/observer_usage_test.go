package dto

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestObserverUsageCannotSerializeCustomerOrUpstreamSecrets(t *testing.T) {
	secret := "fixture-private-personal-value"
	groupID := int64(4)
	bal := 500.25
	bonus := 18.5
	log := AdminUsageLog{UsageLog: UsageLog{ID: 99, UserID: 2, APIKeyID: 3, GroupID: &groupID,
		Model: "public-model", InputTokens: 123, ActualCost: 1.25, UserAgent: &secret, IPAddress: &secret, SessionID: &secret, RequestID: secret,
		User:        &User{ID: 2, Email: secret, Username: secret, Balance: bal},
		UserSummary: &UsageUserSummary{ID: 2, Email: secret, Username: secret, Balance: &bal, BonusBalance: &bonus},
		APIKey:      &APIKey{ID: 3, Name: secret, KeyMasked: secret},
		Group:       &Group{ID: 4, Name: secret},
	}, AccountID: 4, IPAddress: &secret, Account: &AccountSummary{ID: 4, Name: secret, UpstreamHost: "secret.upstream.internal"}, UpstreamRequestID: &secret, ModelMappingChain: &secret}
	encoded, err := json.Marshal(UsageLogForObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), "secret.upstream.internal") {
		t.Fatalf("observer response leaked private field: %s", encoded)
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"user_agent", "ip_address", "session_id", "request_id", "upstream_request_id", "subscription", "model_mapping_chain", "user_summary"} {
		if _, exists := result[name]; exists {
			t.Fatalf("private field %s remains in output", name)
		}
	}
	if userObj, ok := result["user"].(map[string]any); ok {
		if _, exists := userObj["balance"]; exists {
			t.Fatal("observer user object must never serialize balance")
		}
		if _, exists := userObj["bonus_balance"]; exists {
			t.Fatal("observer user object must never serialize bonus_balance")
		}
	}
	if accObj, ok := result["account"].(map[string]any); ok {
		if _, exists := accObj["upstream_host"]; exists {
			t.Fatal("observer account object must never serialize upstream_host")
		}
	}
	if result["actual_cost"] != 1.25 || result["input_tokens"] != float64(123) {
		t.Fatal("usage metrics were changed")
	}
	apiKey, ok := result["api_key"].(map[string]any)
	if !ok {
		t.Fatal("anonymized API key summary is missing")
	}
	if apiKey["key"] != nil {
		t.Fatal("API key secret is serialized")
	}
	if log.User.Email != secret || log.APIKey.KeyMasked != secret || log.Account.Name != secret {
		t.Fatal("redaction mutated an owner/shared snapshot")
	}
}

func TestUsageLogMappers_BalanceAndUpstreamHostBoundaries(t *testing.T) {
	svcLog := &service.UsageLog{
		ID:                  55,
		UserID:              10,
		APIKeyID:            20,
		AccountID:           30,
		Model:               "gpt-5",
		AssociationsCompact: true,
		AccountNameOnly:     true,
		User: &service.User{
			ID:       10,
			Email:    "user@example.test",
			Username: "user10",
			Balance:  42.75,
		},
		Account: &service.Account{
			ID:           30,
			Name:         "Upstream-A",
			UpstreamHost: "api.upstream.test",
		},
	}

	// Regular user DTO must strip account_summary, upstream_host, and user_summary.balance.
	userDTO := UsageLogFromService(svcLog)
	if userDTO.AccountSummary != nil {
		t.Fatalf("regular user DTO must never expose account_summary: %+v", userDTO.AccountSummary)
	}
	if userDTO.UserSummary == nil || userDTO.UserSummary.Balance != nil || userDTO.UserSummary.BonusBalance != nil {
		t.Fatalf("regular user DTO must never expose user_summary balance: %+v", userDTO.UserSummary)
	}

	// Admin DTO exposes user_summary.balance and account.upstream_host.
	adminDTO := UsageLogFromServiceAdmin(svcLog)
	if adminDTO.UserSummary == nil || adminDTO.UserSummary.Balance == nil || *adminDTO.UserSummary.Balance != 42.75 {
		t.Fatalf("admin DTO missing expected balance: %+v", adminDTO.UserSummary)
	}
	if adminDTO.Account == nil || adminDTO.Account.UpstreamHost != "api.upstream.test" {
		t.Fatalf("admin DTO missing expected upstream_host: %+v", adminDTO.Account)
	}
}
