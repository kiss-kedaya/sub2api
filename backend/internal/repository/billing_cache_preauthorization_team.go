package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const liveTeamBalanceWalletKeyPrefix = "billing:live_team_wallet:"

var (
	errInvalidLiveBalanceTeamID                               = errors.New("live balance team id must be positive")
	_                           service.TeamLiveBalanceWallet = (*billingCache)(nil)
)

func liveTeamBalanceWalletKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceWatermarkKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}:watermark", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceGenKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}:gen", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceFenceKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}:fence", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceActiveHoldsKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}:active_holds", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceAttemptKey(teamID int64, attemptID string) string {
	digest := sha256.Sum256([]byte(attemptID))
	return fmt.Sprintf("%s{%d}:attempt:%s", liveTeamBalanceWalletKeyPrefix, teamID, hex.EncodeToString(digest[:]))
}

func liveTeamBalanceAdjustmentKey(teamID int64, eventID string) string {
	digest := sha256.Sum256([]byte(eventID))
	return fmt.Sprintf("%s{%d}:adjust:%s", liveTeamBalanceWalletKeyPrefix, teamID, hex.EncodeToString(digest[:]))
}

// Team-specific live-balance Lua scripts extend the wallet/watermark protocol with:
//   - a monotonic mutation generation key (KEYS[gen]) bumped on every wallet mutation
//     so conflict-repair CAS cannot be fooled by ABA refund+authorize sequences;
//   - a reconcile fence key (KEYS[fence]) that blocks new authorizations and top-ups
//     immediately when an undecodable outbox event requires full reconciliation,
//     without deleting wallet/attempt state needed to settle active holds;
//   - an active_holds counter (KEYS[active_holds]) preventing rebuilds or retirement
//     while any authorization hold is still active in Redis.
var authorizeTeamLiveBalanceScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local watermark = redis.call('GET', KEYS[3])
local state = redis.call('HGET', KEYS[2], 'state')
if state ~= false then
  local initial = redis.call('HGET', KEYS[2], 'initial') or '0'
  local reserved = redis.call('HGET', KEYS[2], 'reserved') or '0'
  local actual = redis.call('HGET', KEYS[2], 'actual') or '0'
  if wallet == false then
    return {3, state, '0', reserved, actual}
  end
  if watermark == false then
    return {3, state, wallet, reserved, actual}
  end
  redis.call('PERSIST', KEYS[1])
  redis.call('PERSIST', KEYS[3])
  if tonumber(state) == 1 then
    redis.call('PERSIST', KEYS[2])
  end
  if initial ~= ARGV[2] then
    return {3, state, wallet, reserved, actual}
  end
  return {2, state, wallet, reserved, actual}
end

if redis.call('GET', KEYS[5]) ~= false then
  return {3, 0, wallet or '0', '0', '0'}
end

if wallet == false then
  if ARGV[4] ~= '1' then
    return {4, 0, '0', '0', '0'}
  end
  redis.call('SET', KEYS[1], ARGV[1])
  redis.call('SET', KEYS[3], ARGV[3])
  redis.call('PERSIST', KEYS[1])
  redis.call('PERSIST', KEYS[3])
  wallet = ARGV[1]
else
  if watermark == false then
    return {3, 0, wallet, '0', '0'}
  end
  redis.call('PERSIST', KEYS[1])
  redis.call('PERSIST', KEYS[3])
end

if tonumber(wallet) < tonumber(ARGV[2]) then
  return {0, 0, wallet, '0', '0'}
end

redis.call('INCRBY', KEYS[1], -tonumber(ARGV[2]))
wallet = redis.call('GET', KEYS[1])
redis.call('HSET', KEYS[2],
  'state', '1',
  'initial', ARGV[2],
  'reserved', ARGV[2],
  'actual', '0')
redis.call('PERSIST', KEYS[2])
redis.call('INCR', KEYS[4])
redis.call('PERSIST', KEYS[4])
redis.call('INCR', KEYS[6])
redis.call('PERSIST', KEYS[6])
return {1, 1, tostring(wallet), ARGV[2], '0'}
`)

var topUpTeamLiveBalanceScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local state = redis.call('HGET', KEYS[2], 'state')
if state == false then
  return {4, 0, wallet or '0', '0', '0'}
end

local reserved = redis.call('HGET', KEYS[2], 'reserved') or '0'
local actual = redis.call('HGET', KEYS[2], 'actual') or '0'
if wallet == false then
  return {3, state, '0', reserved, actual}
end
redis.call('PERSIST', KEYS[1])
if tonumber(state) ~= 1 then
  return {3, state, wallet, reserved, actual}
end
redis.call('PERSIST', KEYS[2])
if tonumber(ARGV[1]) < tonumber(reserved) then
  return {3, state, wallet, reserved, actual}
end
if ARGV[1] == reserved then
  return {2, state, wallet, reserved, actual}
end

if redis.call('GET', KEYS[4]) ~= false then
  return {3, state, wallet, reserved, actual}
end

local additional = tonumber(ARGV[1]) - tonumber(reserved)
if tonumber(wallet) < additional then
  return {0, state, wallet, reserved, actual}
end

redis.call('INCRBY', KEYS[1], -additional)
wallet = redis.call('GET', KEYS[1])
redis.call('HSET', KEYS[2], 'reserved', ARGV[1])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
return {1, state, tostring(wallet), ARGV[1], actual}
`)

var finalizeTeamLiveBalanceScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local state = redis.call('HGET', KEYS[2], 'state')
if state == false then
  return {4, 0, wallet or '0', '0', '0'}
end

local reserved = redis.call('HGET', KEYS[2], 'reserved') or '0'
local actual = redis.call('HGET', KEYS[2], 'actual') or '0'
if wallet == false then
  return {3, state, '0', reserved, actual}
end
redis.call('PERSIST', KEYS[1])
if tonumber(state) == 2 then
  if actual == ARGV[1] then
    local settled_wallet = redis.call('HGET', KEYS[2], 'wallet_after')
    return {2, state, settled_wallet or wallet, reserved, actual}
  end
  return {3, state, wallet, reserved, actual}
end
if tonumber(state) ~= 1 then
  return {3, state, wallet, reserved, actual}
end

local adjustment = tonumber(reserved) - tonumber(ARGV[1])
if adjustment ~= 0 then
  redis.call('INCRBY', KEYS[1], adjustment)
  wallet = redis.call('GET', KEYS[1])
end
redis.call('HSET', KEYS[2], 'state', '2', 'actual', ARGV[1], 'wallet_after', tostring(wallet))
redis.call('EXPIRE', KEYS[2], ARGV[2])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
local cur_holds = tonumber(redis.call('GET', KEYS[4]) or '0')
if cur_holds > 1 then
  redis.call('SET', KEYS[4], tostring(cur_holds - 1))
  redis.call('PERSIST', KEYS[4])
else
  redis.call('DEL', KEYS[4])
end
return {1, 2, tostring(wallet), reserved, ARGV[1]}
`)

var refundTeamLiveBalanceScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local state = redis.call('HGET', KEYS[2], 'state')
if state == false then
  return {4, 0, wallet or '0', '0', '0'}
end

local reserved = redis.call('HGET', KEYS[2], 'reserved') or '0'
local actual = redis.call('HGET', KEYS[2], 'actual') or '0'
if wallet == false then
  return {3, state, '0', reserved, actual}
end
redis.call('PERSIST', KEYS[1])
if tonumber(state) == 3 then
  return {2, state, wallet, reserved, actual}
end
if tonumber(state) ~= 1 then
  return {3, state, wallet, reserved, actual}
end

if tonumber(reserved) ~= 0 then
  redis.call('INCRBY', KEYS[1], tonumber(reserved))
  wallet = redis.call('GET', KEYS[1])
end
redis.call('HSET', KEYS[2], 'state', '3', 'actual', '0')
redis.call('EXPIRE', KEYS[2], ARGV[1])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
local cur_holds = tonumber(redis.call('GET', KEYS[4]) or '0')
if cur_holds > 1 then
  redis.call('SET', KEYS[4], tostring(cur_holds - 1))
  redis.call('PERSIST', KEYS[4])
else
  redis.call('DEL', KEYS[4])
end
return {1, 3, tostring(wallet), reserved, '0'}
`)

var adjustTeamLiveBalanceScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local recorded_delta = redis.call('HGET', KEYS[2], 'delta')
if recorded_delta ~= false then
  if recorded_delta ~= ARGV[1] then
    return {3, 0, wallet or '0', '0', recorded_delta}
  end
  return {2, 0, wallet or '0', '0', recorded_delta}
end

if wallet == false then
  redis.call('HSET', KEYS[2], 'delta', ARGV[1], 'applied', '0')
  redis.call('EXPIRE', KEYS[2], ARGV[2])
  return {4, 0, '0', '0', ARGV[1]}
end

redis.call('PERSIST', KEYS[1])
redis.call('INCRBY', KEYS[1], tonumber(ARGV[1]))
wallet = redis.call('GET', KEYS[1])
redis.call('HSET', KEYS[2], 'delta', ARGV[1], 'applied', '1')
redis.call('EXPIRE', KEYS[2], ARGV[2])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
return {1, 0, tostring(wallet), '0', ARGV[1]}
`)

var adjustTeamLiveBalanceAtWatermarkScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local recorded_delta = redis.call('HGET', KEYS[3], 'delta')
local recorded_event = redis.call('HGET', KEYS[3], 'event')
local recorded_predecessor = redis.call('HGET', KEYS[3], 'predecessor')
if recorded_delta ~= false then
  if recorded_delta ~= ARGV[1]
      or recorded_event ~= ARGV[3]
      or recorded_predecessor ~= ARGV[4] then
    return {3, 0, wallet or '0', '0', recorded_delta}
  end
  return {2, 0, wallet or '0', '0', recorded_delta}
end

if redis.call('GET', KEYS[5]) ~= false then
  return {3, 0, wallet or '0', '0', ARGV[1]}
end

local watermark = redis.call('GET', KEYS[2])
if wallet == false then
  if watermark ~= false then
    return {3, 0, '0', '0', ARGV[1]}
  end
  return {4, 0, '0', '0', ARGV[1]}
end

if watermark == false then
  return {3, 0, wallet, '0', ARGV[1]}
end
redis.call('PERSIST', KEYS[1])
redis.call('PERSIST', KEYS[2])

if tonumber(ARGV[3]) <= tonumber(watermark) then
  return {2, 0, wallet, '0', ARGV[1]}
end

if watermark ~= ARGV[4] then
  return {3, 0, wallet, '0', ARGV[1]}
end

redis.call('INCRBY', KEYS[1], tonumber(ARGV[1]))
wallet = redis.call('GET', KEYS[1])
redis.call('SET', KEYS[2], ARGV[3])
redis.call('PERSIST', KEYS[2])
redis.call('HSET', KEYS[3],
  'delta', ARGV[1],
  'event', ARGV[3],
  'predecessor', ARGV[4],
  'applied', '1')
redis.call('EXPIRE', KEYS[3], ARGV[2])
redis.call('INCR', KEYS[4])
redis.call('PERSIST', KEYS[4])
return {1, 0, tostring(wallet), '0', ARGV[1]}
`)

var adjustTeamLiveBalanceAtWatermarkBatchScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local watermark = redis.call('GET', KEYS[2])
if redis.call('GET', KEYS[4]) ~= false then
  return {3, 0, wallet or '0', '0', '0'}
end
if wallet == false then
  if watermark ~= false then return {3, 0, '0', '0', '0'} end
  return {4, 0, '0', '0', '0'}
end
if watermark == false then return {3, 0, wallet, '0', '0'} end
redis.call('PERSIST', KEYS[1])
redis.call('PERSIST', KEYS[2])
local current = tonumber(watermark)
local walletNumber = tonumber(wallet)
local maxExact = 9007199254740991
if current == nil or walletNumber == nil or current < 0 or current > maxExact or current % 1 ~= 0
    or walletNumber % 1 ~= 0 or math.abs(walletNumber) > maxExact then
  return {3, 0, wallet, '0', '0'}
end
local applied = 0
local deltaSum = 0
local finalWatermark = watermark
local count = tonumber(ARGV[2])
for i = 0, count - 1 do
  local offset = 3 + i * 3
  local eventID = tonumber(ARGV[offset])
  local predecessorID = tonumber(ARGV[offset + 1])
  local delta = tonumber(ARGV[offset + 2])
  if eventID <= current then
    -- Snapshot/replay already includes this event.
  elseif predecessorID ~= current then
    return {3, 0, wallet, '0', tostring(eventID)}
  else
    deltaSum = deltaSum + delta
    if math.abs(deltaSum) > maxExact or math.abs(walletNumber + deltaSum) > maxExact then
      return {3, 0, wallet, '0', '0'}
    end
    current = eventID
    finalWatermark = ARGV[offset]
    applied = applied + 1
  end
end
if deltaSum ~= 0 then
  redis.call('INCRBY', KEYS[1], string.format('%.0f', deltaSum))
  wallet = redis.call('GET', KEYS[1])
end
if applied > 0 then
  redis.call('SET', KEYS[2], finalWatermark)
  redis.call('INCR', KEYS[3])
  redis.call('PERSIST', KEYS[3])
end
redis.call('PERSIST', KEYS[2])
local outcome = 1
if applied == 0 then outcome = 2 end
return {outcome, 0, wallet, '0', '0'}
`)

var initializeTeamLiveBalanceAtWatermarkScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local watermark = redis.call('GET', KEYS[2])
if redis.call('GET', KEYS[4]) ~= false then
  return {3, 0, wallet or '0', '0', '0'}
end
if wallet == false and watermark == false then
  redis.call('SET', KEYS[1], ARGV[1])
  redis.call('SET', KEYS[2], ARGV[2])
  redis.call('PERSIST', KEYS[1])
  redis.call('PERSIST', KEYS[2])
  redis.call('INCR', KEYS[3])
  redis.call('PERSIST', KEYS[3])
  return {1, 0, ARGV[1], '0', '0'}
end
if wallet ~= false and watermark ~= false then
  redis.call('PERSIST', KEYS[1])
  redis.call('PERSIST', KEYS[2])
  return {2, 0, wallet, '0', '0'}
end
return {3, 0, wallet or '0', '0', '0'}
`)

var fenceTeamLiveBalanceScript = redis.NewScript(`
local cur = tonumber(redis.call('GET', KEYS[1]))
local req = tonumber(ARGV[1]) or 0
if cur == nil or req > cur then
  redis.call('SET', KEYS[1], ARGV[1])
end
redis.call('PERSIST', KEYS[1])
redis.call('INCR', KEYS[2])
redis.call('PERSIST', KEYS[2])
return 1
`)

var rebuildTeamLiveBalanceAtWatermarkScript = redis.NewScript(`
local wallet = redis.call('GET', KEYS[1])
local watermark = redis.call('GET', KEYS[2])
local gen = redis.call('GET', KEYS[3])
local active_holds = tonumber(redis.call('GET', KEYS[5]) or '0')
if active_holds > 0 then
  return {3, 0, wallet or '0', '0', '0'}
end
if ARGV[4] == '1' then
  if wallet ~= false then return {3, 0, wallet, '0', '0'} end
elseif wallet ~= ARGV[3] then
  return {3, 0, wallet or '0', '0', '0'}
end
if ARGV[6] == '1' then
  if watermark ~= false then return {3, 0, wallet or '0', '0', '0'} end
elseif watermark ~= ARGV[5] then
  return {3, 0, wallet or '0', '0', '0'}
end
if ARGV[8] == '1' then
  if gen ~= false then return {3, 0, wallet or '0', '0', '0'} end
elseif gen ~= ARGV[7] then
  return {3, 0, wallet or '0', '0', '0'}
end
redis.call('SET', KEYS[1], ARGV[1])
redis.call('SET', KEYS[2], ARGV[2])
redis.call('PERSIST', KEYS[1])
redis.call('PERSIST', KEYS[2])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
local fence = tonumber(redis.call('GET', KEYS[4]))
if fence ~= nil and fence <= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[4])
end
return {1, 0, ARGV[1], '0', '0'}
`)

var retireTeamLiveBalanceIfIdleScript = redis.NewScript(`
local active_holds = tonumber(redis.call('GET', KEYS[5]) or '0')
if active_holds > 0 then
  local wallet = redis.call('GET', KEYS[1])
  return {3, 0, wallet or '0', '0', '0'}
end
redis.call('DEL', KEYS[1], KEYS[2], KEYS[4])
redis.call('INCR', KEYS[3])
redis.call('PERSIST', KEYS[3])
return {1, 0, '0', '0', '0'}
`)

func validateTeamLiveBalanceIdentity(teamID int64, attemptID string) error {
	if teamID <= 0 {
		return errInvalidLiveBalanceTeamID
	}
	if attemptID == "" {
		return errInvalidLiveBalanceAttemptID
	}
	return nil
}

func (c *billingCache) GetTeamLiveBalance(ctx context.Context, teamID int64) (float64, bool, error) {
	if teamID <= 0 {
		return 0, false, errInvalidLiveBalanceTeamID
	}
	values, err := c.rdb.MGet(ctx, liveTeamBalanceWalletKey(teamID), liveTeamBalanceFenceKey(teamID)).Result()
	if err != nil {
		return 0, false, fmt.Errorf("get team live balance: %w", err)
	}
	if len(values) != 2 {
		return 0, false, fmt.Errorf("get team live balance: unexpected reply length %d", len(values))
	}
	if values[1] != nil {
		// Reconcile fence is active: never expose potentially stale live wallet funds;
		// force callers to fall back to the authoritative PostgreSQL effective balance.
		return 0, false, nil
	}
	value, ok := values[0].(string)
	if !ok {
		return 0, false, nil
	}
	units, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("parse team live balance: %w", err)
	}
	return liveBalanceUnitsToFloat(units), true, nil
}

func (c *billingCache) AuthorizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, fallbackBalance, holdAmount float64) (service.LiveBalanceResult, error) {
	return c.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx, teamID, attemptID, fallbackBalance, 0, holdAmount, true)
}

func (c *billingCache) AuthorizeExistingTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, holdAmount float64) (service.LiveBalanceResult, error) {
	return c.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx, teamID, attemptID, 0, 0, holdAmount, false)
}

func (c *billingCache) AuthorizeTeamLiveBalanceAtWatermarkIfSafe(
	ctx context.Context,
	teamID int64,
	attemptID string,
	fallbackBalance float64,
	fallbackWatermark int64,
	holdAmount float64,
	allowInitialize bool,
) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	if fallbackWatermark < 0 || fallbackWatermark > maxExactLuaInteger {
		return service.LiveBalanceResult{}, errors.New("team live balance initialization watermark is invalid")
	}
	fallbackUnits, err := liveBalanceMoneyToUnits(fallbackBalance, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("fallback balance: %w", err)
	}
	holdUnits, err := liveBalanceMoneyToUnits(holdAmount, true)
	if err != nil || holdAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("hold amount: %w", errInvalidLiveBalanceMoney)
	}

	raw, err := authorizeTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
		liveTeamBalanceActiveHoldsKey(teamID),
	}, fallbackUnits, holdUnits, fallbackWatermark, boolToRedisFlag(allowInitialize)).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("initialize team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) TopUpTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, targetHoldAmount float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	targetUnits, err := liveBalanceMoneyToUnits(targetHoldAmount, true)
	if err != nil || targetHoldAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("target hold amount: %w", errInvalidLiveBalanceMoney)
	}
	raw, err := topUpTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
	}, targetUnits).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("update team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) ReadTeamLiveBalanceAttempt(ctx context.Context, teamID int64, attemptID string) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	return c.runTeamLiveBalanceScript(ctx, readLiveBalanceAttemptScript, teamID, attemptID)
}

func (c *billingCache) FinalizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, actualAmount float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	actualUnits, err := liveBalanceMoneyToUnits(actualAmount, false)
	if err != nil || actualAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("actual amount: %w", errInvalidLiveBalanceMoney)
	}
	raw, err := finalizeTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceActiveHoldsKey(teamID),
	}, actualUnits, int(liveBalanceTerminalAttemptTTL.Seconds())).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("update team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) RefundTeamLiveBalance(ctx context.Context, teamID int64, attemptID string) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	raw, err := refundTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceActiveHoldsKey(teamID),
	}, int(liveBalanceTerminalAttemptTTL.Seconds())).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("update team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) AdjustTeamLiveBalance(ctx context.Context, teamID int64, eventID string, delta float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, eventID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	deltaUnits, err := liveBalanceMoneyToUnits(delta, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("team balance adjustment: %w", err)
	}
	raw, err := adjustTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAdjustmentKey(teamID, eventID),
		liveTeamBalanceGenKey(teamID),
	}, deltaUnits, int(liveBalanceAdjustmentEventTTL.Seconds())).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("adjust team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) InvalidateTeamLiveBalance(ctx context.Context, teamID int64) error {
	if teamID <= 0 {
		return errInvalidLiveBalanceTeamID
	}
	return c.rdb.Del(ctx, liveTeamBalanceWalletKey(teamID), liveTeamBalanceWatermarkKey(teamID), liveTeamBalanceFenceKey(teamID)).Err()
}

func (c *billingCache) FenceTeamLiveBalance(ctx context.Context, teamID int64, minWatermark int64) error {
	if teamID <= 0 {
		return errInvalidLiveBalanceTeamID
	}
	if minWatermark < 0 || minWatermark > maxExactLuaInteger {
		return errors.New("team live balance fence watermark is invalid")
	}
	_, err := fenceTeamLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceFenceKey(teamID),
		liveTeamBalanceGenKey(teamID),
	}, strconv.FormatInt(minWatermark, 10)).Result()
	if err != nil {
		return fmt.Errorf("fence team live balance: %w", err)
	}
	return nil
}

func (c *billingCache) RetireTeamLiveBalanceIfIdle(ctx context.Context, teamID int64) (service.LiveBalanceResult, error) {
	if teamID <= 0 {
		return service.LiveBalanceResult{}, errInvalidLiveBalanceTeamID
	}
	raw, err := retireTeamLiveBalanceIfIdleScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
		liveTeamBalanceActiveHoldsKey(teamID),
	}).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("retire team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) AdjustTeamLiveBalanceAtWatermark(
	ctx context.Context,
	teamID int64,
	eventID string,
	eventWatermark int64,
	predecessorWatermark int64,
	deltaUnits int64,
) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, eventID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	if eventWatermark <= 0 || predecessorWatermark < 0 || eventWatermark > maxExactLuaInteger {
		return service.LiveBalanceResult{}, errors.New("team live balance event watermark is invalid")
	}
	if deltaUnits == 0 || deltaUnits > maxExactLuaInteger || deltaUnits < -maxExactLuaInteger {
		return service.LiveBalanceResult{}, errInvalidLiveBalanceMoney
	}

	raw, err := adjustTeamLiveBalanceAtWatermarkScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceAdjustmentKey(teamID, eventID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
	}, deltaUnits, int(liveBalanceAdjustmentEventTTL.Seconds()), eventWatermark, predecessorWatermark).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("adjust team live balance at watermark: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) AdjustTeamLiveBalanceAtWatermarkBatch(
	ctx context.Context,
	teamID int64,
	events []service.TeamLiveBalanceAdjustmentEvent,
) (service.LiveBalanceResult, error) {
	if teamID <= 0 {
		return service.LiveBalanceResult{}, errInvalidLiveBalanceTeamID
	}
	if len(events) == 0 {
		return service.LiveBalanceResult{Outcome: service.LiveBalanceOutcomeIdempotent}, nil
	}
	args := make([]any, 0, 2+len(events)*3)
	args = append(args, int(liveBalanceAdjustmentEventTTL.Seconds()), len(events))
	for i, event := range events {
		if event.TeamID != teamID || event.ID <= 0 || event.PredecessorID < 0 ||
			event.ID > maxExactLuaInteger || event.DeltaUnits == 0 ||
			event.DeltaUnits > maxExactLuaInteger || event.DeltaUnits < -maxExactLuaInteger {
			return service.LiveBalanceResult{}, fmt.Errorf("invalid team live balance outbox event at index %d", i)
		}
		if i > 0 && (event.ID <= events[i-1].ID || event.PredecessorID != events[i-1].ID) {
			return service.LiveBalanceResult{}, fmt.Errorf("non-contiguous team live balance outbox batch at index %d", i)
		}
		args = append(args, event.ID, event.PredecessorID, event.DeltaUnits)
	}
	raw, err := adjustTeamLiveBalanceAtWatermarkBatchScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
	}, args...).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("adjust team live balance at watermark batch: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) InitializeTeamLiveBalanceAtWatermark(
	ctx context.Context,
	teamID int64,
	balance float64,
	watermark int64,
) (service.LiveBalanceResult, error) {
	if teamID <= 0 {
		return service.LiveBalanceResult{}, errInvalidLiveBalanceTeamID
	}
	if watermark < 0 || watermark > maxExactLuaInteger {
		return service.LiveBalanceResult{}, errors.New("team live balance initialization watermark is invalid")
	}
	balanceUnits, err := liveBalanceMoneyToUnits(balance, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("team live balance initialization: %w", err)
	}

	raw, err := initializeTeamLiveBalanceAtWatermarkScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
	}, balanceUnits, watermark).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("initialize team live balance at watermark: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) LoadTeamLiveBalanceWatermarkState(
	ctx context.Context,
	teamID int64,
) (service.LiveBalanceWatermarkState, error) {
	var state service.LiveBalanceWatermarkState
	if teamID <= 0 {
		return state, errInvalidLiveBalanceTeamID
	}
	values, err := c.rdb.MGet(ctx,
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
	).Result()
	if err != nil {
		return state, fmt.Errorf("load team live balance watermark state: %w", err)
	}
	if len(values) != 3 {
		return state, fmt.Errorf("load team live balance watermark state: unexpected reply length %d", len(values))
	}
	if raw, ok := values[0].(string); ok {
		state.WalletValue = raw
		state.WalletExists = true
	}
	if raw, ok := values[1].(string); ok {
		state.WatermarkValue = raw
		state.WatermarkExists = true
	}
	if raw, ok := values[2].(string); ok {
		state.GenerationValue = raw
		state.GenerationExists = true
	}
	return state, nil
}

func (c *billingCache) RebuildTeamLiveBalanceAtWatermark(
	ctx context.Context,
	teamID int64,
	expected service.LiveBalanceWatermarkState,
	balance float64,
	watermark int64,
) (service.LiveBalanceResult, error) {
	if teamID <= 0 {
		return service.LiveBalanceResult{}, errInvalidLiveBalanceTeamID
	}
	if watermark < 0 || watermark > maxExactLuaInteger {
		return service.LiveBalanceResult{}, errors.New("team live balance rebuild watermark is invalid")
	}
	balanceUnits, err := liveBalanceMoneyToUnits(balance, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("team live balance rebuild: %w", err)
	}
	args := []any{strconv.FormatInt(balanceUnits, 10), strconv.FormatInt(watermark, 10)}
	if expected.WalletExists {
		args = append(args, expected.WalletValue, "0")
	} else {
		args = append(args, "", "1")
	}
	if expected.WatermarkExists {
		args = append(args, expected.WatermarkValue, "0")
	} else {
		args = append(args, "", "1")
	}
	if expected.GenerationExists {
		args = append(args, expected.GenerationValue, "0")
	} else {
		args = append(args, "", "1")
	}
	raw, err := rebuildTeamLiveBalanceAtWatermarkScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceWatermarkKey(teamID),
		liveTeamBalanceGenKey(teamID),
		liveTeamBalanceFenceKey(teamID),
		liveTeamBalanceActiveHoldsKey(teamID),
	}, args...).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("rebuild team live balance watermark: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) runTeamLiveBalanceScript(ctx context.Context, script *redis.Script, teamID int64, attemptID string, args ...any) (service.LiveBalanceResult, error) {
	raw, err := script.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
	}, args...).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("update team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}
