-- One token is 1,000,000 units. Each elapsed microsecond adds rate units.
-- The maximum uint32 burst fits in Lua's exact integer range at this scale.
local now = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local unit = 1000000
local capacity = tonumber(ARGV[3]) * unit

local stored = redis.call('HMGET', KEYS[1], 'units', 'at')
local units = tonumber(stored[1]) or capacity
local at = tonumber(stored[2]) or now
units = math.min(capacity, units + math.max(0, now - at) * rate)
-- An older timestamp may consume a token, but must not refill it or move the clock back.
at = math.max(at, now)

local allowed = 0
if units >= unit then
    allowed = 1
    units = units - unit
end

local wait = 0
if units < unit then
    wait = at - now + math.ceil((unit - units) / rate)
end

redis.call('HSET', KEYS[1], 'units', string.format('%.0f', units), 'at', string.format('%.0f', at))
-- Once idle long enough to refill from empty, recreating the bucket full is equivalent.
local ttl = math.ceil((at - now + math.ceil(capacity / rate)) / 1000)
redis.call('PEXPIRE', KEYS[1], ttl)
return {allowed, math.floor(units / unit), wait}
