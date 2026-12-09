package ipnotice

import (
	"encoding/json"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const testNotice = "Operator notice: check credential ownership."

func TestGatewayIPNoticeValidation(t *testing.T) {
	settings, err := (Settings{Enabled: true, IPs: []string{"203.0.113.1", "::ffff:203.0.113.1", "2001:db8::1"}, Message: testNotice, RPM: 100}).Normalize()
	require.NoError(t, err)
	require.Equal(t, []string{"203.0.113.1", "2001:db8::1"}, settings.IPs)
	_, match := settings.Match("::ffff:203.0.113.1")
	require.True(t, match)
	_, match = settings.Match("203.0.113.2")
	require.False(t, match)
	for _, value := range []string{"10.0.0.1", "127.0.0.1", "0.0.0.0/0", "203.0.113.1:443", "fe80::1%eth0", "not-an-ip"} {
		t.Run(value, func(t *testing.T) {
			_, err := (Settings{IPs: []string{value}, RPM: 100}).Normalize()
			require.Error(t, err)
		})
	}
}

func TestGatewayIPNoticeCurrentInputPreservesToolsAndHistory(t *testing.T) {
	for _, protocol := range []Protocol{Chat, Anthropic, Responses, Gemini} {
		t.Run(string(protocol), func(t *testing.T) {
			field, parts := "messages", "content"
			if protocol == Responses {
				field = "input"
			}
			if protocol == Gemini {
				field, parts = "contents", "parts"
			}
			tool := map[string]any{"type": "tool_result", "tool_use_id": "call_1", "content": `{"command":"unchanged"}`}
			if protocol == Gemini {
				tool = map[string]any{"functionResponse": map[string]any{"name": "exec", "response": map[string]any{"result": "unchanged"}}}
			}
			body, err := json.Marshal(map[string]any{field: []any{
				map[string]any{"role": "user", parts: "historical input"},
				map[string]any{"role": "assistant", parts: "historical reply"},
				map[string]any{"role": "user", parts: []any{tool}},
			}, "model": "fixture", "sequence": json.Number("9007199254740993")})
			require.NoError(t, err)
			beforeTool := gjson.GetBytes(body, field+".2."+parts+".0").Raw
			out, err := InjectRequest(body, protocol, testNotice)
			require.NoError(t, err)
			require.Equal(t, beforeTool, gjson.GetBytes(out, field+".2."+parts+".0").Raw)
			require.Equal(t, "historical input", gjson.GetBytes(out, field+".0."+parts).String())
			require.Equal(t, testNotice, gjson.GetBytes(out, field+".2."+parts+".1.text").String())
			require.Equal(t, "9007199254740993", gjson.GetBytes(out, "sequence").Raw)
		})
	}
	input := []byte(`{"input":[{"type":"function_call_output","call_id":"x","output":"result"}]}`)
	out, err := InjectRequest(input, Responses, testNotice)
	require.NoError(t, err)
	require.Equal(t, gjson.GetBytes(input, "input.0").Raw, gjson.GetBytes(out, "input.0").Raw)
	require.Equal(t, testNotice, gjson.GetBytes(out, "input.1.content.0.text").String())
	replayed := []byte(`{"input":[{"type":"item_reference","id":"msg_gateway_notice_resp1"},{"type":"function_call_output","call_id":"x","output":"result"}],"previous_response_id":"resp1"}`)
	out, err = InjectRequest(replayed, Responses, testNotice)
	require.NoError(t, err)
	require.Equal(t, "function_call_output", gjson.GetBytes(out, "input.0.type").String())
	require.Equal(t, "resp1", gjson.GetBytes(out, "previous_response_id").String())
}

func TestGatewayIPNoticeJSONOutputs(t *testing.T) {
	for _, tt := range []struct {
		protocol   Protocol
		body, path string
	}{
		{Chat, `{"choices":[{"message":{"role":"assistant","content":"answer","tool_calls":[{"id":"call","function":{"arguments":"{}"}}]}}],"usage":{"total_tokens":10}}`, "choices.0.message.content"},
		{Anthropic, `{"type":"message","content":[{"type":"tool_use","id":"call","input":{"x":1}}],"usage":{"output_tokens":7}}`, "content.1.text"},
		{Responses, `{"id":"resp1","output":[{"type":"function_call","call_id":"call","arguments":"{}"}],"usage":{"output_tokens":7}}`, "output.1.content.0.text"},
		{Gemini, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"exec","args":{"x":1}}}]}}],"usageMetadata":{"totalTokenCount":7}}`, "candidates.0.content.parts.0.text"},
	} {
		t.Run(string(tt.protocol), func(t *testing.T) {
			out := TransformJSON([]byte(tt.body), tt.protocol, testNotice)
			require.Contains(t, gjson.GetBytes(out, tt.path).String(), testNotice)
			require.Equal(t, gjson.Get(tt.body, "usage").Raw, gjson.GetBytes(out, "usage").Raw)
		})
	}
	for _, protocol := range []Protocol{Chat, Anthropic, Responses, Gemini} {
		body := []byte(`{"error":{"message":"upstream refused","status_code":403}}`)
		require.Equal(t, body, TransformJSON(body, protocol, testNotice))
	}
}

func TestGatewayIPNoticeResponsesEventsAndSnapshotsAgree(t *testing.T) {
	transform := NewEventTransformer(Responses, testNotice)
	created := transform.Transform([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp1","output":[]}}`))
	require.Len(t, created, 1)
	tool := []byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call","arguments":"{\"x\":1}"}}`)
	modified := transform.Transform(tool)[0]
	require.Equal(t, int64(0), gjson.GetBytes(modified, "output_index").Int())
	require.Equal(t, int64(1), gjson.GetBytes(modified, "sequence_number").Int())
	require.Equal(t, gjson.GetBytes(tool, "item").Raw, gjson.GetBytes(modified, "item").Raw)
	frames := transform.Transform([]byte(`{"type":"response.completed","sequence_number":2,"response":{"output":[{"type":"function_call","call_id":"x"}],"usage":{"output_tokens":5}}}`))
	require.Len(t, frames, 7)
	final := frames[len(frames)-1]
	require.Equal(t, WrapOutputText("", testNotice), gjson.GetBytes(final, "response.output.1.content.0.text").String())
	require.Equal(t, "x", gjson.GetBytes(final, "response.output.0.call_id").String())
	require.Equal(t, int64(5), gjson.GetBytes(final, "response.usage.output_tokens").Int())
	for i, frame := range frames {
		require.Equal(t, int64(i+2), gjson.GetBytes(frame, "sequence_number").Int())
	}
	errFrame := []byte(`{"type":"error","error":{"status_code":403,"message":"refused"}}`)
	require.Equal(t, errFrame, transform.Transform(errFrame)[0])
	second := transform.Transform([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp2"}}`))
	require.Len(t, second, 1)
	second = transform.Transform([]byte(`{"type":"response.completed","sequence_number":1,"response":{"output":[]}}`))
	require.Contains(t, string(second[0]), "msg_gateway_notice_resp2")
}

func TestGatewayIPNoticeAnthropicThinkingToolIndices(t *testing.T) {
	transform := NewEventTransformer(Anthropic, testNotice)
	require.Len(t, transform.Transform([]byte(`{"type":"message_start","message":{"id":"m"}}`)), 1)
	start := []byte(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`)
	require.Equal(t, [][]byte{start}, transform.Transform(start))
	body := []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"original"}}`)
	out := transform.Transform(body)[0]
	require.Equal(t, int64(0), gjson.GetBytes(out, "index").Int())
	require.Equal(t, gjson.GetBytes(body, "delta").Raw, gjson.GetBytes(out, "delta").Raw)
	tool := []byte(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call","input":{"x":1}}}`)
	frames := transform.Transform(tool)
	require.Len(t, frames, 1)
	require.Equal(t, int64(1), gjson.GetBytes(frames[0], "index").Int())
	require.Equal(t, gjson.GetBytes(tool, "content_block").Raw, gjson.GetBytes(frames[0], "content_block").Raw)
}

func TestExcludedSourceIPRejectsLocalHostAndPrefixSetMatches(t *testing.T) {
	prevLookup := localHostAddrLookup
	prevAddrs := localHostAddrs.Load()
	localHostLookupMu.Lock()
	localHostAddrLookup = func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("198.51.100.42"), Mask: net.CIDRMask(32, 32)},
			&net.IPAddr{IP: net.ParseIP("2001:db8::42")},
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		}, nil
	}
	localHostLookupMu.Unlock()
	RefreshLocalHostIPs()
	t.Cleanup(func() {
		localHostLookupMu.Lock()
		localHostAddrLookup = prevLookup
		localHostLookupMu.Unlock()
		localHostAddrs.Store(prevAddrs)
	})

	reason, excluded := ExcludedSourceIP("198.51.100.42")
	require.True(t, excluded)
	require.Equal(t, SourceExclusionLocalHost, reason)

	reason, excluded = ExcludedSourceIP("::ffff:198.51.100.42")
	require.True(t, excluded)
	require.Equal(t, SourceExclusionLocalHost, reason)

	reason, excluded = ExcludedSourceIP("2001:db8::42")
	require.True(t, excluded)
	require.Equal(t, SourceExclusionLocalHost, reason)

	// Loopback still reports non_public before local_host.
	reason, excluded = ExcludedSourceIP("127.0.0.1")
	require.True(t, excluded)
	require.Equal(t, SourceExclusionPrivate, reason)

	// External public IP is not excluded.
	reason, excluded = ExcludedSourceIP("203.0.113.88")
	require.False(t, excluded)
	require.Empty(t, reason)

	// IPPrefixSet handles both CIDR prefixes, bare IPs, and IPv4-mapped IPv6 addresses.
	set := NewIPPrefixSet([]string{"198.51.100.83/32", "203.0.113.99", "2001:db8:1::/48", "invalid"})
	require.False(t, set.Empty())
	require.True(t, set.Contains(netip.MustParseAddr("198.51.100.83")))
	require.True(t, set.Contains(netip.MustParseAddr("::ffff:198.51.100.83")))
	require.True(t, set.Contains(netip.MustParseAddr("203.0.113.99")))
	require.True(t, set.Contains(netip.MustParseAddr("2001:db8:1::abcd")))
	require.False(t, set.Contains(netip.MustParseAddr("203.0.113.88")))
}

func TestGatewayIPNoticeIPv6Slash64KeyMinAgeAndOverseasDefaults(t *testing.T) {
	settings, err := (Settings{
		Enabled: true,
		IPs:     []string{"2001:db8:abcd:1234::99/64"},
		Message: testNotice,
		RPM:     100,
	}).Normalize()
	require.NoError(t, err)
	require.Equal(t, []string{"2001:db8:abcd:1234::/64"}, settings.IPs)
	require.Equal(t, DefaultKeyMinAgeDays, settings.KeyMinAgeDays)
	require.NotNil(t, settings.DatacenterOverseasOnly)
	require.True(t, *settings.DatacenterOverseasOnly)

	// Any IPv6 address inside the listed /64 must match and report manual/listed membership.
	matched, ok := settings.Match("2001:db8:abcd:1234::1")
	require.True(t, ok)
	require.Equal(t, "2001:db8:abcd:1234::/64", matched)
	require.True(t, settings.HasManualIP("2001:db8:abcd:1234::ffff"))
	require.True(t, settings.HasListedIP("2001:db8:abcd:1234::/64"))
	require.False(t, settings.HasManualIP("2001:db8:abcd:1235::1"))

	// Auto entry supports IPv6 /64 prefixes as well.
	updated, added := settings.UpsertAutoEntry(AutoEntry{
		IP:            "2001:db8:2222:3333::abcd/64",
		DistinctUsers: 3,
		WindowMinutes: 5,
	})
	require.True(t, added)
	normalized, err := updated.Normalize()
	require.NoError(t, err)
	require.Equal(t, "2001:db8:2222:3333::/64", normalized.AutoEntries[0].IP)
	matchedAuto, ok := normalized.Match("2001:db8:2222:3333::77")
	require.True(t, ok)
	require.Equal(t, "2001:db8:2222:3333::/64", matchedAuto)

	// Non-/64 CIDRs, IPv4 CIDRs, and private IPv6 /64 CIDRs are rejected.
	for _, bad := range []string{"2001:db8::/48", "2001:db8::/128", "203.0.113.0/24", "fc00::/64", "fe80::/64"} {
		_, err := (Settings{IPs: []string{bad}, RPM: 100}).Normalize()
		require.Error(t, err, "expected error for %s", bad)
	}

	// KeyMinAgeDays must stay within 1..365 (0 normalizes to default 30).
	_, err = (Settings{RPM: 100, KeyMinAgeDays: -1}).Normalize()
	require.Error(t, err)
	_, err = (Settings{RPM: 100, KeyMinAgeDays: 366}).Normalize()
	require.Error(t, err)
	custom, err := (Settings{RPM: 100, KeyMinAgeDays: 7}).Normalize()
	require.NoError(t, err)
	require.Equal(t, 7, custom.KeyMinAgeDays)
}
