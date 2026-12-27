package ratelimit

// Key layout (docs/data/quota-and-rate-limit.md §3; all per project):
//
//	rl:conc:<project_id>                        integer concurrency counter
//	rl:conc:lease:<project_id>:<request_id>     lease key (PX = lease TTL, default 120s)
//	rl:conc:exp:<project_id>                    auxiliary ZSET member=<request_id>, score=lease expiry (ms, Redis TIME)
//	rl:rpm:<project_id>                         ZSET member=<request_id>, score=request time (ms, Redis TIME)
//	rl:tpm:<project_id>:<slice>                 string counters, one per slice (default 1s), PX = slice TTL (120s)
//	rl:tpm:total:<project_id>                   string counter mirror of TPM reservations (PX = slice TTL)
//	quota:month:<project_id>:<yyyymm>           string counter, UTC natural month, PXAT = next month start + 7d
//	quota:personal:<org_id>:<user_id>:<yyyymm>  string counter (micro-pt), UTC natural month, PXAT = next month start + 7d
//
// rl:conc:exp is the lease expiry index used to satisfy the documented
// crash-release guarantee ("租约 TTL 120s 后自然释放"): expired entries are
// pruned on every acquire/heartbeat/release and the integer counter is healed
// to the live lease count, so a crashed process cannot leak a slot for longer
// than the lease TTL. It also provides the nearest-release hint for
// Retry-After on concurrency rejections.
//
// All clocks come from Redis TIME inside the scripts (T-QL-06): no gateway
// local clock is accepted as a script argument.

// acquireScript is the single atomic decision + deduction script
// (docs/data/quota-and-rate-limit.md §2, §3): concurrency → RPM → TPM → monthly
// quota → personal pt quota, in that order; the first exceeded dimension
// rejects immediately and all earlier mutations are rolled back so a rejected
// request consumes nothing in any dimension.
//
// KEYS:
//
//	1 rl:conc:<pid>
//	2 rl:conc:lease:<pid>:<rid>
//	3 rl:conc:exp:<pid>
//	4 rl:rpm:<pid>
//	5 rl:tpm:total:<pid>
//
// ARGV:
//
//	 1 request_id
//	 2 rpm_limit
//	 3 tpm_limit
//	 4 concurrency_limit
//	 5 monthly_token_quota
//	 6 reserve_tokens
//	 7 window_ms
//	 8 slice_ms
//	 9 slice_count
//	10 lease_ttl_ms
//	11 slice_ttl_ms
//	12 tpm_prefix        (rl:tpm:<pid>:)
//	13 monthly_prefix    (quota:month:<pid>:)
//	14 personal_flag     (1 = personal dimension enabled, 0 = skipped)
//	15 personal_quota    (monthly personal quota, micro-pt)
//	16 reserve_pt        (pt reservation in micro-pt)
//	17 personal_prefix   (quota:personal:<org_id>:<user_id>:)
//
// Returns (all integers):
//
//	{decision, limit_requests, remaining_requests, reset_requests_ms,
//	 limit_tokens, remaining_tokens, reset_tokens_ms, retry_after_ms,
//	 monthly_used, personal_used}
//
// decision: 0 allowed, 1 concurrency, 2 rpm, 3 tpm, 4 monthly quota,
// 5 personal quota.
const acquireScript = `
-- civil_from_days / days_from_civil are Howard Hinnant's proleptic Gregorian
-- calendar algorithms; os.date is not available in Redis Lua.
local function civil_from_days(z)
  z = z + 719468
  local era = math.floor(z / 146097)
  local doe = z - era * 146097
  local yoe = math.floor((doe - math.floor(doe / 1460) + math.floor(doe / 36524) - math.floor(doe / 146096)) / 365)
  local y = yoe + era * 400
  local doy = doe - (365 * yoe + math.floor(yoe / 4) - math.floor(yoe / 100))
  local mp = math.floor((5 * doy + 2) / 153)
  local d = doy - math.floor((153 * mp + 2) / 5) + 1
  local m = mp + (mp < 10 and 3 or -9)
  if m <= 2 then y = y + 1 end
  return y, m, d
end

local function days_from_civil(y, m, d)
  if m <= 2 then y = y - 1 end
  local era = math.floor(y / 400)
  local yoe = y - era * 400
  local mp = (m + 9) % 12
  local doy = math.floor((153 * mp + 2) / 5) + d - 1
  local doe = yoe * 365 + math.floor(yoe / 4) - math.floor(yoe / 100) + doy
  return era * 146097 + doe - 719468
end

local t = redis.call('TIME')
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local rid = ARGV[1]
local rpm_limit = tonumber(ARGV[2])
local tpm_limit = tonumber(ARGV[3])
local conc_limit = tonumber(ARGV[4])
local monthly_quota = tonumber(ARGV[5])
local reserve = tonumber(ARGV[6])
if reserve < 0 then reserve = 0 end
local window_ms = tonumber(ARGV[7])
local slice_ms = tonumber(ARGV[8])
local slice_count = tonumber(ARGV[9])
local lease_ttl_ms = tonumber(ARGV[10])
local slice_ttl_ms = tonumber(ARGV[11])
local tpm_prefix = ARGV[12]
local monthly_prefix = ARGV[13]
local personal_flag = tonumber(ARGV[14]) or 0
local personal_quota = tonumber(ARGV[15]) or 0
local reserve_pt = tonumber(ARGV[16]) or 0
if reserve_pt < 0 then reserve_pt = 0 end
local personal_prefix = ARGV[17]
if personal_flag ~= 1 then
  personal_quota = 0
  reserve_pt = 0
end

local current_slice = math.floor(now_ms / slice_ms)
local state_ttl_ms = lease_ttl_ms * 2

-- rpm_snapshot prunes members outside the sliding window and returns
-- (count, remaining, reset_ms).
local function rpm_snapshot()
  redis.call('ZREMRANGEBYSCORE', KEYS[4], '-inf', now_ms - window_ms)
  local count = redis.call('ZCARD', KEYS[4])
  local reset_ms = window_ms
  if count > 0 then
    local oldest = redis.call('ZRANGE', KEYS[4], 0, 0, 'WITHSCORES')
    if oldest[2] then
      reset_ms = tonumber(oldest[2]) + window_ms - now_ms
      if reset_ms < 0 then reset_ms = 0 end
    end
  end
  local remaining = rpm_limit - count
  if remaining < 0 then remaining = 0 end
  return count, remaining, reset_ms
end

-- tpm_snapshot sums the slice_count slices covering the sliding window,
-- deletes the slice that just fell out of the window and returns
-- (sum, reset_ms) where reset_ms is when the oldest non-empty slice leaves the
-- window (the earliest token release time).
local function tpm_snapshot()
  redis.call('DEL', tpm_prefix .. tostring(current_slice - slice_count))
  local sum = 0
  local oldest = nil
  for i = 0, slice_count - 1 do
    local idx = current_slice - i
    local v = tonumber(redis.call('GET', tpm_prefix .. tostring(idx)) or '0')
    if v ~= 0 then
      sum = sum + v
      if v > 0 then oldest = idx end
    end
  end
  -- A negative delta (release with actual < reserved) may land in a later
  -- slice than its reservation; the sum can temporarily dip below zero once
  -- the reservation slice leaves the window. Clamp at zero so this accounting
  -- artifact can never grant extra headroom.
  if sum < 0 then sum = 0 end
  local reset_ms = window_ms
  if oldest ~= nil then
    reset_ms = oldest * slice_ms + window_ms - now_ms
    if reset_ms < 1 then reset_ms = 1 end
  end
  return sum, reset_ms
end

local function month_key(prefix)
  local day = math.floor(now_ms / 1000 / 86400)
  local y, m = civil_from_days(day)
  local ny, nm = y, m + 1
  if nm > 12 then nm = 1; ny = ny + 1 end
  local next_month_start_s = days_from_civil(ny, nm, 1) * 86400
  local expire_ms = (next_month_start_s + 7 * 86400) * 1000
  return prefix .. string.format('%04d%02d', y, m), expire_ms
end

local function monthly_key()
  return month_key(monthly_prefix)
end

-- rollback_conc undoes this request's concurrency lease (only if it is ours).
local function rollback_conc()
  if redis.call('EXISTS', KEYS[2]) == 1 then
    redis.call('DEL', KEYS[2])
    redis.call('ZREM', KEYS[3], rid)
    local c = tonumber(redis.call('GET', KEYS[1]) or '0')
    if c > 0 then redis.call('DECR', KEYS[1]) end
  end
end

local mkey, monthly_expire_ms = monthly_key()
local monthly_used = tonumber(redis.call('GET', mkey) or '0')

-- 1) Concurrency: prune expired leases, heal the counter from live leases,
-- INCR and roll back (DECR) when over the limit.
redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', now_ms)
local live = redis.call('ZCARD', KEYS[3])
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
if cur ~= live then
  redis.call('SET', KEYS[1], tostring(live))
  cur = live
end
local after_inc = redis.call('INCR', KEYS[1])
if after_inc > conc_limit then
  redis.call('DECR', KEYS[1])
  local rpm_count, rpm_remaining, rpm_reset = rpm_snapshot()
  local tpm_sum, tpm_reset = tpm_snapshot()
  local tpm_remaining = tpm_limit - tpm_sum
  if tpm_remaining < 0 then tpm_remaining = 0 end
  local retry_ms = lease_ttl_ms
  local first = redis.call('ZRANGE', KEYS[3], 0, 0, 'WITHSCORES')
  if first[2] then
    retry_ms = tonumber(first[2]) - now_ms
    if retry_ms < 1 then retry_ms = 1 end
  end
  return {1, rpm_limit, rpm_remaining, rpm_reset, tpm_limit, tpm_remaining, tpm_reset, retry_ms, monthly_used, 0}
end
redis.call('SET', KEYS[2], '1', 'PX', lease_ttl_ms)
redis.call('ZADD', KEYS[3], now_ms + lease_ttl_ms, rid)
redis.call('PEXPIRE', KEYS[3], state_ttl_ms)
redis.call('PEXPIRE', KEYS[1], state_ttl_ms)

-- 2) RPM: sliding window ZSET.
local rpm_count, rpm_remaining_before, rpm_reset = rpm_snapshot()
if rpm_count >= rpm_limit then
  rollback_conc()
  local tpm_sum, tpm_reset = tpm_snapshot()
  local tpm_remaining = tpm_limit - tpm_sum
  if tpm_remaining < 0 then tpm_remaining = 0 end
  return {2, rpm_limit, 0, rpm_reset, tpm_limit, tpm_remaining, tpm_reset, rpm_reset, monthly_used, 0}
end
redis.call('ZADD', KEYS[4], now_ms, rid)
redis.call('PEXPIRE', KEYS[4], window_ms + 1000)
local rpm_remaining_after = rpm_limit - rpm_count - 1
-- rpm_remaining_before == rpm_limit - rpm_count (for later rollbacks)
-- After ZADD the oldest member is unchanged (or the new request when the
-- window was empty, in which case rpm_reset is window_ms).

-- 3) TPM: reserve on entry.
local tpm_sum, tpm_reset_before = tpm_snapshot()
local tpm_remaining_before = tpm_limit - tpm_sum
if tpm_remaining_before < 0 then tpm_remaining_before = 0 end
if tpm_sum + reserve > tpm_limit then
  rollback_conc()
  redis.call('ZREM', KEYS[4], rid)
  local retry_ms = tpm_reset_before
  if retry_ms < 1 then retry_ms = 1 end
  return {3, rpm_limit, rpm_remaining_before, rpm_reset, tpm_limit, tpm_remaining_before, tpm_reset_before, retry_ms, monthly_used, 0}
end
local tpm_remaining_after = tpm_limit - (tpm_sum + reserve)
if tpm_remaining_after < 0 then tpm_remaining_after = 0 end
local tpm_reset_after = tpm_reset_before
if tpm_sum <= 0 and reserve > 0 then
  tpm_reset_after = current_slice * slice_ms + window_ms - now_ms
  if tpm_reset_after < 1 then tpm_reset_after = 1 end
end
if reserve > 0 then
  local slice_key = tpm_prefix .. tostring(current_slice)
  redis.call('INCRBY', slice_key, reserve)
  redis.call('PEXPIRE', slice_key, slice_ttl_ms)
  redis.call('INCRBY', KEYS[5], reserve)
  redis.call('PEXPIRE', KEYS[5], slice_ttl_ms)
end

-- 4) Monthly quota: reserve on entry, TTL to end of month + 7 days.
if monthly_used + reserve > monthly_quota then
  rollback_conc()
  redis.call('ZREM', KEYS[4], rid)
  if reserve > 0 then
    local slice_key = tpm_prefix .. tostring(current_slice)
    local sv = redis.call('INCRBY', slice_key, -reserve)
    if sv == 0 then redis.call('DEL', slice_key) end
    local tv = redis.call('INCRBY', KEYS[5], -reserve)
    if tv == 0 then redis.call('DEL', KEYS[5]) end
  end
  return {4, rpm_limit, rpm_remaining_before, rpm_reset, tpm_limit, tpm_remaining_before, tpm_reset_before, 0, monthly_used, 0}
end
if reserve > 0 then
  monthly_used = redis.call('INCRBY', mkey, reserve)
  redis.call('PEXPIREAT', mkey, monthly_expire_ms)
end

-- 5) Personal quota (Personal API Keys only; skipped for 不扣预算模型):
-- reserve pt on entry, TTL to end of month + 7 days. A rejection rolls back
-- concurrency, RPM, TPM and the project monthly reservation.
local personal_used = 0
if personal_flag == 1 then
  local pkey, personal_expire_ms = month_key(personal_prefix)
  personal_used = tonumber(redis.call('GET', pkey) or '0')
  -- Reject when the member is already at/over quota (exhausted = used >=
  -- quota) or when the new reservation would exceed it, even if reserve_pt
  -- is 0 (zero-reserve path, e.g. no current price version). This makes
  -- quota 0 (禁止调用) reject every call regardless of reserve_pt.
  if personal_quota <= 0 or personal_used >= personal_quota or personal_used + reserve_pt > personal_quota then
    rollback_conc()
    redis.call('ZREM', KEYS[4], rid)
    if reserve > 0 then
      local slice_key = tpm_prefix .. tostring(current_slice)
      local sv = redis.call('INCRBY', slice_key, -reserve)
      if sv == 0 then redis.call('DEL', slice_key) end
      local tv = redis.call('INCRBY', KEYS[5], -reserve)
      if tv == 0 then redis.call('DEL', KEYS[5]) end
      monthly_used = redis.call('INCRBY', mkey, -reserve)
      if monthly_used == 0 then redis.call('DEL', mkey) end
    end
    return {5, rpm_limit, rpm_remaining_before, rpm_reset, tpm_limit, tpm_remaining_before, tpm_reset_before, 0, monthly_used, personal_used}
  end
  if reserve_pt > 0 then
    personal_used = redis.call('INCRBY', pkey, reserve_pt)
    redis.call('PEXPIREAT', pkey, personal_expire_ms)
  end
end
return {0, rpm_limit, rpm_remaining_after, rpm_reset, tpm_limit, tpm_remaining_after, tpm_reset_after, 0, monthly_used, personal_used}
`

// releaseScript releases the concurrency lease (only if still held) and
// applies the reserve-then-reconcile delta (actual - reserved, may be
// negative) to the current TPM slice, the TPM total mirror, the monthly quota
// counter and (when enabled) the personal pt counter (delta in micro-pt).
//
// KEYS:
//
//	1 rl:conc:<pid>
//	2 rl:conc:lease:<pid>:<rid>
//	3 rl:conc:exp:<pid>
//	4 rl:tpm:total:<pid>
//
// ARGV:
//
//	1 request_id
//	2 delta (actual - reserved, signed)
//	3 slice_ms
//	4 slice_ttl_ms
//	5 tpm_prefix
//	6 monthly_prefix
//	7 personal_flag (1 = personal dimension was reserved)
//	8 personal_prefix (quota:personal:<org_id>:<user_id>:)
//	9 personal_delta (actual pt - reserved pt, signed, micro-pt)
//
// Returns {conc_released, slice_value, total_value, monthly_value,
// personal_value}.
const releaseScript = `
local function civil_from_days(z)
  z = z + 719468
  local era = math.floor(z / 146097)
  local doe = z - era * 146097
  local yoe = math.floor((doe - math.floor(doe / 1460) + math.floor(doe / 36524) - math.floor(doe / 146096)) / 365)
  local y = yoe + era * 400
  local doy = doe - (365 * yoe + math.floor(yoe / 4) - math.floor(yoe / 100))
  local mp = math.floor((5 * doy + 2) / 153)
  local m = mp + (mp < 10 and 3 or -9)
  if m <= 2 then y = y + 1 end
  return y, m
end

local function days_from_civil(y, m, d)
  if m <= 2 then y = y - 1 end
  local era = math.floor(y / 400)
  local yoe = y - era * 400
  local mp = (m + 9) % 12
  local doy = math.floor((153 * mp + 2) / 5) + d - 1
  local doe = yoe * 365 + math.floor(yoe / 4) - math.floor(yoe / 100) + doy
  return era * 146097 + doe - 719468
end

local t = redis.call('TIME')
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local rid = ARGV[1]
local delta = tonumber(ARGV[2])
local slice_ms = tonumber(ARGV[3])
local slice_ttl_ms = tonumber(ARGV[4])
local tpm_prefix = ARGV[5]
local monthly_prefix = ARGV[6]
local personal_flag = tonumber(ARGV[7]) or 0
local personal_prefix = ARGV[8]
local personal_delta = tonumber(ARGV[9]) or 0

local released = 0
if redis.call('EXISTS', KEYS[2]) == 1 then
  redis.call('DEL', KEYS[2])
  redis.call('ZREM', KEYS[3], rid)
  released = 1
end
-- Prune expired leases and heal the counter to the live lease count, so an
-- expired lease (crash / lost lease) never decrements another request's slot
-- and never leaks a slot.
redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', now_ms)
local live = redis.call('ZCARD', KEYS[3])
local c = tonumber(redis.call('GET', KEYS[1]) or '0')
if live == 0 then
  redis.call('DEL', KEYS[1])
  redis.call('DEL', KEYS[3])
elseif c ~= live then
  redis.call('SET', KEYS[1], tostring(live))
end

local day = math.floor(now_ms / 1000 / 86400)
local y, m = civil_from_days(day)
local ny, nm = y, m + 1
if nm > 12 then nm = 1; ny = ny + 1 end
local next_month_start_s = days_from_civil(ny, nm, 1) * 86400
local mkey = monthly_prefix .. string.format('%04d%02d', y, m)
local monthly_expire_ms = (next_month_start_s + 7 * 86400) * 1000

local slice_key = tpm_prefix .. tostring(math.floor(now_ms / slice_ms))
local slice_val = 0
local total_val = 0
local monthly_val = 0
if delta ~= 0 then
  slice_val = redis.call('INCRBY', slice_key, delta)
  if slice_val < 0 then
    slice_val = 0
    redis.call('SET', slice_key, '0')
  end
  redis.call('PEXPIRE', slice_key, slice_ttl_ms)
  total_val = redis.call('INCRBY', KEYS[4], delta)
  if total_val < 0 then
    total_val = 0
    redis.call('SET', KEYS[4], '0')
  end
  redis.call('PEXPIRE', KEYS[4], slice_ttl_ms)
  monthly_val = redis.call('INCRBY', mkey, delta)
  if monthly_val < 0 then
    monthly_val = 0
    redis.call('SET', mkey, '0')
  end
  redis.call('PEXPIREAT', mkey, monthly_expire_ms)
else
  slice_val = tonumber(redis.call('GET', slice_key) or '0')
  total_val = tonumber(redis.call('GET', KEYS[4]) or '0')
  monthly_val = tonumber(redis.call('GET', mkey) or '0')
end

-- Personal pt counter: reconcile by actual pt - reserved pt (signed); a
-- counter driven below zero clamps at zero (same as the monthly counter).
local personal_val = 0
if personal_flag == 1 then
  local pkey = personal_prefix .. string.format('%04d%02d', y, m)
  if personal_delta ~= 0 then
    personal_val = redis.call('INCRBY', pkey, personal_delta)
    if personal_val < 0 then
      personal_val = 0
      redis.call('SET', pkey, '0')
    end
    redis.call('PEXPIREAT', pkey, monthly_expire_ms)
  else
    personal_val = tonumber(redis.call('GET', pkey) or '0')
  end
end
return {released, slice_val, total_val, monthly_val, personal_val}
`

// heartbeatScript renews a concurrency lease if it is still alive. A lease
// that already expired (crash, event-loop pause longer than the lease TTL) is
// not resurrected: the script returns 0 and prunes the expiry entry.
//
// KEYS: 1 rl:conc:lease:<pid>:<rid>, 2 rl:conc:exp:<pid>, 3 rl:conc:<pid>
// ARGV: 1 request_id, 2 lease_ttl_ms
// Returns 1 when renewed, 0 when the lease was lost.
const heartbeatScript = `
local t = redis.call('TIME')
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local rid = ARGV[1]
local lease_ttl_ms = tonumber(ARGV[2])
if redis.call('EXISTS', KEYS[1]) == 0 then
  redis.call('ZREM', KEYS[2], rid)
  redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now_ms)
  local live = redis.call('ZCARD', KEYS[2])
  if live == 0 then
    redis.call('DEL', KEYS[3])
    redis.call('DEL', KEYS[2])
  else
    redis.call('SET', KEYS[3], tostring(live))
  end
  return 0
end
redis.call('PEXPIRE', KEYS[1], lease_ttl_ms)
redis.call('ZADD', KEYS[2], now_ms + lease_ttl_ms, rid)
redis.call('PEXPIRE', KEYS[2], lease_ttl_ms * 2)
redis.call('PEXPIRE', KEYS[3], lease_ttl_ms * 2)
return 1
`
