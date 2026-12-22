package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAccountOpsRobotNotificationContainsFourFields(t *testing.T) {
	value, restored, threshold, used, percent := 2.973, 11.053, 3.0, 92.0, 90.0
	at := time.Date(2026, 10, 7, 5, 5, 26, 0, time.UTC)
	for _, tc := range []struct {
		name, kind, phase, title, balance, threshold string
		details                                      *AccountOpsDetails
	}{
		{"balance", "balance_threshold", "alert", "上游账户余额不足", "$2.973", "$3", &AccountOpsDetails{Balance: &value, Threshold: &threshold, Unit: "USD", ObservedAt: &at}},
		{"recovery", "balance_threshold", "recovery", "上游账户余额已恢复", "$11.053", "$3", &AccountOpsDetails{Balance: &restored, Threshold: &threshold, Unit: "USD", ObservedAt: &at}},
		{"oauth", "quota_threshold", "alert", "上游账户额度不足", "8%（7d）", "10%（已用 90%）", &AccountOpsDetails{UsedPercent: &used, ThresholdPercent: &percent, Window: "7d", ResetsAt: &at}},
		{"failure", "balance_low", "", "上游账户余额不足", "未获取", "不适用", nil},
		{"weekly", "weekly_quota", "", "上游账户周额度已用尽", "未获取", "不适用", nil},
	} {
		for _, provider := range []string{"wecom", "dingtalk", "feishu"} {
			t.Run(tc.name+"/"+provider, func(t *testing.T) {
				svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
				svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
				raw := map[string]string{"wecom": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake", "dingtalk": "https://oapi.dingtalk.com/robot/send?access_token=fake", "feishu": "https://open.feishu.cn/open-apis/bot/v2/hook/fake-id"}[provider]
				cipher, err := svc.encryptor.Encrypt(raw)
				require.NoError(t, err)
				calls := 0
				svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(request *http.Request) (*http.Response, error) {
					calls++
					var payload map[string]any
					require.NoError(t, json.NewDecoder(request.Body).Decode(&payload))
					var content string
					title := tc.title
					if provider == "feishu" {
						card := requireOpsType[map[string]any](t, payload["card"])
						header := requireOpsType[map[string]any](t, card["header"])
						require.Equal(t, title, requireOpsType[map[string]any](t, header["title"])["content"])
						if tc.phase == "recovery" {
							require.Equal(t, "green", header["template"])
						}
						elements := requireOpsType[[]any](t, card["elements"])
						require.Len(t, elements, 1)
						element := requireOpsType[map[string]any](t, elements[0])
						text := requireOpsType[map[string]any](t, element["text"])
						content = requireOpsType[string](t, text["content"])
					} else {
						markdown := requireOpsType[map[string]any](t, payload["markdown"])
						key := "content"
						if provider == "dingtalk" {
							key = "text"
							require.Equal(t, title, markdown["title"])
						}
						content = requireOpsType[string](t, markdown[key])
						heading, fields, ok := strings.Cut(content, "\n")
						require.True(t, ok)
						require.Equal(t, "### "+title, heading)
						content = strings.ReplaceAll(fields, "**", "")
					}
					require.Equal(t, "账户：ExampleKey (#18)\n余额："+tc.balance+"\n阈值："+tc.threshold+"\n时间：2026-10-07 13:05:26", content)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"code":0}`)), Header: http.Header{}}, nil
				})}
				event := &AccountOpsEvent{AccountID: 18, AccountName: "ExampleKey", Kind: tc.kind, Phase: tc.phase, LastSeen: at, Occurrences: 17, Details: tc.details, HTTPStatus: 402, Signal: "balance_error_code"}
				message := svc.notificationMessage(event)
				require.Contains(t, message.html, "建议操作")
				if tc.phase == "recovery" {
					require.Contains(t, message.html, "恢复时余额")
				}
				require.NoError(t, svc.sendRobot(context.Background(), AccountOpsWebhook{Provider: provider, urlCipher: cipher}, message))
				require.Equal(t, 1, calls)
			})
		}
	}
}

func TestAccountOpsBarkNotificationUsesEncryptedURLAndJSONBody(t *testing.T) {
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	raw := "https://api.day.app/synthetic-device-key"
	cipher, err := svc.encryptor.Encrypt(raw)
	require.NoError(t, err)
	called := false
	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		called = true
		require.Equal(t, raw, req.URL.String())
		var payload map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
		require.Equal(t, "账号运维测试", payload["title"])
		require.Equal(t, "账户：test", payload["body"])
		require.Equal(t, "account-ops", payload["group"])
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":200}`)), Header: http.Header{}}, nil
	})}
	message := accountOpsMessage{robotTitle: "账号运维测试", plain: "账户：test"}
	require.NoError(t, svc.sendRobot(context.Background(), AccountOpsWebhook{Provider: "bark", urlCipher: cipher}, message))
	require.True(t, called)
}

func TestAccountOpsBarkRejectsOversizedResponse(t *testing.T) {
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	cipher, err := svc.encryptor.Encrypt("https://api.day.app/synthetic-device-key")
	require.NoError(t, err)
	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", 16385))), Header: http.Header{}}, nil
	})}
	err = svc.sendRobot(context.Background(), AccountOpsWebhook{Provider: "bark", urlCipher: cipher}, accountOpsMessage{robotTitle: "test", plain: "body"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Bark")
}

func TestAccountOpsOfficialURLs(t *testing.T) {
	for _, raw := range []string{"http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake", "https://qyapi.weixin.qq.com.evil.test/cgi-bin/webhook/send?key=fake", "https://qyapi.weixin.qq.com:443/cgi-bin/webhook/send?key=fake", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake&redirect=evil"} {
		require.Error(t, validateAccountOpsURL("wecom", raw))
	}
	require.NoError(t, validateAccountOpsURL("wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake"))
	require.NoError(t, validateAccountOpsURL("bark", "https://api.day.app/device-key"))
	require.Error(t, validateAccountOpsURL("bark", "https://api.day.app/device-key?level=critical"))
}
func TestAccountOpsEncryptedRetainedRedactedConfig(t *testing.T) {
	settings := &accountOpsSettingsStub{}
	svc := NewAccountOpsService(settings, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	var c AccountOpsConfig
	require.NoError(t, json.Unmarshal([]byte(`{"enabled":true,"balance_low":true,"cooldown_minutes":60,"webhooks":[{"id":"one","provider":"dingtalk","enabled":true,"url":"https://oapi.dingtalk.com/robot/send?access_token=fakeonly","secret":"fake-secret"}]}`), &c))
	require.NoError(t, svc.SaveConfig(context.Background(), c))
	require.NotContains(t, settings.raw, "fakeonly")
	require.NotContains(t, settings.raw, "fake-secret")
	got, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "cipher")
	require.NotContains(t, string(raw), "fakeonly")
	require.True(t, got.Webhooks[0].URLConfigured)
	require.NoError(t, svc.SaveConfig(context.Background(), got))
	got.Webhooks[0].Provider = "feishu"
	require.Error(t, svc.SaveConfig(context.Background(), got))
	got.Webhooks[0].Provider = "dingtalk"
	got.Webhooks[0].ClearSecret = true
	require.NoError(t, svc.SaveConfig(context.Background(), got))
	got, err = svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.False(t, got.Webhooks[0].SecretConfigured)
}

type opsTestEncryptor struct{}

func (opsTestEncryptor) Encrypt(s string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte(s)), nil
}
func (opsTestEncryptor) Decrypt(s string) (string, error) {
	b, e := base64.StdEncoding.DecodeString(s)
	return string(b), e
}

type opsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f opsRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAccountOpsRobotSigningAndBusinessCodes(t *testing.T) {
	for _, provider := range []string{"wecom", "dingtalk", "feishu"} {
		t.Run(provider, func(t *testing.T) {
			svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
			svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
			raw := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake"
			if provider == "dingtalk" {
				raw = "https://oapi.dingtalk.com/robot/send?access_token=fake"
			}
			if provider == "feishu" {
				raw = "https://open.feishu.cn/open-apis/bot/v2/hook/fake-id"
			}
			cipher, _ := svc.encryptor.Encrypt(raw)
			secret, _ := svc.encryptor.Encrypt("fake-secret")
			w := AccountOpsWebhook{Provider: provider, urlCipher: cipher}
			if provider != "wecom" {
				w.secretCipher = secret
			}
			responseBody := `{"errcode":0}`
			if provider == "feishu" {
				responseBody = `{"code":0}`
			}
			svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				var p map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
				require.Contains(t, fmt.Sprint(p), "Sub2API")
				if provider == "dingtalk" {
					ts := r.URL.Query().Get("timestamp")
					require.NotEmpty(t, ts)
					h := hmac.New(sha256.New, []byte("fake-secret"))
					_, _ = h.Write([]byte(ts + "\nfake-secret"))
					require.Equal(t, base64.StdEncoding.EncodeToString(h.Sum(nil)), r.URL.Query().Get("sign"))
				}
				if provider == "feishu" {
					ts := requireOpsType[string](t, p["timestamp"])
					h := hmac.New(sha256.New, []byte(ts+"\nfake-secret"))
					require.Equal(t, base64.StdEncoding.EncodeToString(h.Sum(nil)), p["sign"])
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(responseBody)), Header: http.Header{}}, nil
			})}
			require.NoError(t, svc.sendRobot(context.Background(), w, accountOpsMessage{title: "Sub2API test", plain: "Sub2API test", markdown: "Sub2API test"}))
			responseBody = `{"errcode":310000,"code":19024,"errmsg":"https://secret.example/token"}`
			svc.robotLast = map[string]time.Time{}
			err := svc.sendRobot(context.Background(), w, accountOpsMessage{title: "Sub2API test", plain: "Sub2API test", markdown: "Sub2API test"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret.example")
		})
	}
}
func TestAccountOpsChannelRetrySkipsSuccessfulDestinations(t *testing.T) {
	settings := &accountOpsSettingsStub{}
	sender := &accountOpsSenderStub{}
	repo := &accountOpsRepoStub{}
	svc := NewAccountOpsService(settings, repo, sender)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.invalid"
	cfg.UseAdminEmail = opsBool(false)
	cfg.Webhooks = []AccountOpsWebhook{{ID: "robot", Provider: "feishu", Enabled: true, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/fake-id"}}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	calls := 0
	body := `{"code":1}`
	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	e := &AccountOpsEvent{AccountID: 7, Kind: "balance_low", Attempts: 1}
	svc.deliverNotification(context.Background(), e)
	require.Equal(t, "failed", repo.state)
	require.Equal(t, 1, sender.calls)
	body = `{"code":0}`
	e.Attempts = 2
	svc.deliverNotification(context.Background(), e)
	require.Equal(t, 1, sender.calls)
	require.Equal(t, 2, calls)
	require.Equal(t, "sent", repo.state)
}

func TestAccountOpsProviderRequiresExplicitNumericZero(t *testing.T) {
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	cipher, _ := svc.encryptor.Encrypt("https://open.feishu.cn/open-apis/bot/v2/hook/fake-id")
	w := AccountOpsWebhook{Provider: "feishu", urlCipher: cipher}
	for _, body := range []string{`{}`, `{"code":null}`, `{"code":"0"}`, `{"code":1}`} {
		t.Run(body, func(t *testing.T) {
			svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			require.Error(t, svc.sendRobot(context.Background(), w, accountOpsMessage{title: "Sub2API"}))
		})
	}
}

type opsChangingSender struct{ change func() }

func (s opsChangingSender) SendEmail(context.Context, string, string, string) error {
	s.change()
	return nil
}
func TestAccountOpsReloadsRemovedDestinationBeforeSending(t *testing.T) {
	settings := &accountOpsSettingsStub{}
	svc := NewAccountOpsService(settings, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.invalid"
	cfg.UseAdminEmail = opsBool(false)
	cfg.Webhooks = []AccountOpsWebhook{{ID: "robot", Provider: "feishu", Enabled: true, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/fake-id"}}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	svc.email = opsChangingSender{change: func() { cfg.Webhooks = nil; require.NoError(t, svc.SaveConfig(context.Background(), cfg)) }}
	sends := 0
	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		sends++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
	})}
	svc.deliverNotification(context.Background(), &AccountOpsEvent{AccountID: 1, Kind: "balance_low"})
	require.Zero(t, sends)
}

type opsReservationStub struct {
	accountOpsRepoStub
	duringWait func()
}

func (s *opsReservationStub) ReserveRobotDelivery(context.Context, *AccountOpsEvent, string, string, string) (bool, error) {
	s.duringWait()
	return true, nil
}
func TestAccountOpsRecoveryDuringRateWaitStopsDelivery(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Hour)
	balance := &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 5.0, "unit": "USD"}}
	a := &Account{ID: 1, Type: AccountTypeAPIKey, Extra: map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: balance}}}
	repo := &opsReservationStub{duringWait: func() { balance.Data["remaining"] = 6.0 }}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, repo, nil)
	svc.SetNotificationDependencies(&opsAccountsStub{account: a}, opsTestEncryptor{}, true, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5, Unit: "USD"}}
	cfg.Webhooks = []AccountOpsWebhook{{ID: "robot", Provider: "feishu", Enabled: true, URL: "https://open.feishu.cn/open-apis/bot/v2/hook/fake-id"}}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	calls := 0
	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
	})}
	event, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, now)
	require.Equal(t, "active", state)
	svc.deliverNotification(context.Background(), event)
	require.Zero(t, calls)
	require.Equal(t, "resolved", repo.state)
}

func requireOpsType[T any](t *testing.T, value any) T {
	t.Helper()
	result, ok := value.(T)
	require.True(t, ok, "unexpected payload type %T", value)
	return result
}

func TestAccountOpsRobotRateLimitParallelDifferentWebhooksAndCancelRollback(t *testing.T) {
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(nil, opsTestEncryptor{}, true, "Asia/Shanghai")
	svc.robotLast = nil // verify lazy init

	urlA := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=alpha-secret"
	urlB := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=beta-secret"
	staleKey := "stale-entry"
	cipherA, err := svc.encryptor.Encrypt(urlA)
	require.NoError(t, err)
	cipherB, err := svc.encryptor.Encrypt(urlB)
	require.NoError(t, err)

	svc.robotClient = &http.Client{Transport: opsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})}

	// Seed an expired entry and verify it is pruned, while keys are SHA-256 hex digests (no raw URL).
	svc.robotLast = map[string]time.Time{staleKey: time.Now().Add(-time.Minute)}
	msg := accountOpsMessage{title: "test", plain: "test", markdown: "test"}
	wA := AccountOpsWebhook{Provider: "wecom", urlCipher: cipherA}
	wB := AccountOpsWebhook{Provider: "wecom", urlCipher: cipherB}

	require.NoError(t, svc.sendRobot(context.Background(), wA, msg))
	keyA := hashRobotURL(urlA)
	svc.robotMu.Lock()
	_, staleExists := svc.robotLast[staleKey]
	_, rawExists := svc.robotLast[urlA]
	slotA1 := svc.robotLast[keyA]
	svc.robotMu.Unlock()
	require.False(t, staleExists, "expired robotLast entry must be pruned")
	require.False(t, rawExists, "raw webhook URL must not be stored in robotLast")
	require.False(t, slotA1.IsZero())

	// A different webhook must NOT serialize behind urlA's 3.1s cooldown.
	start := time.Now()
	require.NoError(t, svc.sendRobot(context.Background(), wB, msg))
	require.Less(t, time.Since(start), time.Second)

	// Cancelling a waiting call for urlA must return immediately and CAS-rollback only its own slot.
	cancelCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = svc.sendRobot(cancelCtx, wA, msg)
	require.EqualError(t, err, "robot request cancelled")
	svc.robotMu.Lock()
	require.True(t, svc.robotLast[keyA].Equal(slotA1), "cancelled waiter must roll back its own reserved slot")
	svc.robotMu.Unlock()

	// Concurrent cancel must not clobber a later caller's slot.
	svc.robotMu.Lock()
	futureSlot := time.Now().Add(10 * time.Second)
	svc.robotLast[keyA] = futureSlot
	svc.robotMu.Unlock()
	// Verify two distinct goroutines cancelling / proceeding remain race-free.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		c, stop := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		_ = svc.sendRobot(c, wA, msg)
	}()
	go func() {
		defer wg.Done()
		c, stop := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		_ = svc.sendRobot(c, wB, msg)
	}()
	wg.Wait()
	svc.robotMu.Lock()
	require.True(t, svc.robotLast[keyA].Equal(futureSlot))
	svc.robotMu.Unlock()
}

func TestAccountOpsObserveAndDeliveryDeduplicatesByUpstream(t *testing.T) {
	settings := &accountOpsSettingsStub{}
	sender := &accountOpsSenderStub{}
	repo := &accountOpsRepoStub{}
	svc := NewAccountOpsService(settings, repo, sender)

	acc1 := &Account{ID: 71, Name: "RelayOps-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay-ops.example.invalid/claude/v1"}}
	acc2 := &Account{ID: 72, Name: "RelayOps-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay-ops.example.invalid/openai/v1"}}
	accUID2 := &Account{ID: 73, Name: "RelayOps-UID2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay-ops.example.invalid/v1"}, Extra: map[string]any{UpstreamBillingUserIDExtraKey: int64(202)}}
	accOfficial := &Account{ID: 74, Name: "Official-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://api.openai.com/v1"}}
	svc.SetNotificationDependencies(&opsMultiAccountsStub{accounts: map[int64]*Account{71: acc1, 72: acc2, 73: accUID2, 74: accOfficial}}, opsTestEncryptor{}, true, "Asia/Shanghai")

	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.BalanceLow = true
	cfg.CooldownMinutes = 30
	cfg.Recipient = "ops@example.invalid"
	cfg.UseAdminEmail = opsBool(false)
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))

	// 1. Observe() groups runtime balance_low events for ungrouped sibling accounts into the same upstream auto group.
	lowBody := []byte(`{"error":{"code":"insufficient_balance","message":"insufficient balance"}}`)
	svc.Observe(acc1, 402, http.Header{}, lowBody)
	svc.Observe(acc2, 402, http.Header{}, lowBody)
	svc.Observe(accUID2, 402, http.Header{}, lowBody)
	svc.Observe(accOfficial, 402, http.Header{}, lowBody)

	popEvent := func() AccountOpsEvent {
		select {
		case ev := <-svc.queue:
			return ev
		default:
			t.Fatal("expected AccountOpsEvent in queue")
			return AccountOpsEvent{}
		}
	}
	ev1 := popEvent()
	ev2 := popEvent()
	evUID2 := popEvent()
	evOfficial := popEvent()

	require.Equal(t, ev1.GroupID, ev2.GroupID, "sibling accounts on same relay must share Observe GroupID")
	require.True(t, strings.HasPrefix(ev1.GroupID, "auto:h1_"))
	require.Equal(t, "relay-ops.example.invalid", ev1.GroupName)
	require.NotEqual(t, ev1.GroupID, evUID2.GroupID, "distinct user_id must not share Observe GroupID")
	require.Equal(t, "account:74", evOfficial.GroupID, "official API must remain per-account")

	// 2. deliverNotification suppresses a second event from another group pointing to the same upstream within cooldown.
	eGroupA := &AccountOpsEvent{ID: "ev-a", AccountID: 71, AccountName: "RelayOps-1", GroupID: "manual-group-a", GroupName: "GroupA", Kind: "balance_low", HTTPStatus: 402, Signal: "balance_error_code"}
	eGroupB := &AccountOpsEvent{ID: "ev-b", AccountID: 72, AccountName: "RelayOps-2", GroupID: "manual-group-b", GroupName: "GroupB", Kind: "balance_low", HTTPStatus: 402, Signal: "balance_error_code"}
	eGroupUID2 := &AccountOpsEvent{ID: "ev-uid2", AccountID: 73, AccountName: "RelayOps-UID2", GroupID: "manual-group-c", GroupName: "GroupC", Kind: "balance_low", HTTPStatus: 402, Signal: "balance_error_code"}

	svc.deliverNotification(context.Background(), eGroupA)
	require.Equal(t, "sent", repo.state)
	require.Equal(t, 1, sender.calls)

	svc.deliverNotification(context.Background(), eGroupB)
	require.Equal(t, "suppressed", repo.state, "second group on same upstream must be suppressed within cooldown")
	require.Equal(t, 1, sender.calls)

	svc.deliverNotification(context.Background(), eGroupUID2)
	require.Equal(t, "sent", repo.state, "distinct upstream user_id must still deliver")
	require.Equal(t, 2, sender.calls)

	// 3. Consolidated multi-account message renders affected upstream summary, while single-account omits it.
	val, th := 2.5, 10.0
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	multiMsg := svc.notificationMessage(&AccountOpsEvent{
		AccountID: 71, AccountName: "RelayOps-1", GroupID: "manual-group-a", GroupName: "relay-ops.example.invalid",
		Kind: "balance_threshold", Phase: "alert", LastSeen: at,
		Details: &AccountOpsDetails{
			Balance: &val, Threshold: &th, Unit: "USD",
			UpstreamHost: "relay-ops.example.invalid", AffectedAccountCount: 5, AffectedAccountNames: []string{"RelayOps-1", "RelayOps-2"},
		},
	})
	require.Contains(t, multiMsg.plain, "上游范围：relay-ops.example.invalid · 共 5 个账号（RelayOps-1、RelayOps-2 等）")
	require.Contains(t, multiMsg.html, "同上游范围")
	require.Contains(t, multiMsg.html, "共 5 个账号")
}
