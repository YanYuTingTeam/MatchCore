-- Each call executes on the Redis primary. Its clock is authoritative for both
-- seat deadlines and key expiry across all MatchCore processes.
local prefix = KEYS[1]
local op = ARGV[1]
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local function roomkey(room, kind) return prefix .. 'room:' .. room .. ':' .. kind end
local function sessionkey(sid) return prefix .. 'session:' .. sid end
local function playerkey(owner) return prefix .. 'player:' .. owner end
local function roomStatus(room, requiresHeartbeat)
    local status = tonumber(redis.call('HGET', prefix .. 'status', room))
    if not status then return requiresHeartbeat and 3 or 0 end
    if status == 3 then
        return tonumber(redis.call('GET', roomkey(room, 'status-lease'))) or 3
    end
    return status
end
local function admits(status, after)
    return status == 0 or (status == 1 and after)
end
local function pendingSeats(room)
    local holds = roomkey(room, 'holds')
    redis.call('ZREMRANGEBYSCORE', holds, '-inf', now)
    return holds
end
-- Let an index containing only expiring reservations expire on its own.
-- A confirmed membership holds the index for as long as that session lives.
local function expirePlayerIndex(index)
    local last = redis.call('ZREVRANGE', index, 0, 0, 'WITHSCORES')
    if #last == 0 then return end
    if last[2] == 'inf' or tonumber(last[2]) == math.huge then
        redis.call('PERSIST', index)
    else
        redis.call('PEXPIREAT', index, last[2])
    end
end

if op == 'status' then
    local ttl = tonumber(ARGV[2])
    for i = 3, #ARGV, 2 do
        local room, status = ARGV[i], ARGV[i+1]
        local lease = roomkey(room, 'status-lease')
        if ttl > 0 then
            -- Persist the fallback even after the heartbeat key expires.
            redis.call('HSET', prefix .. 'status', room, 3)
            redis.call('PSETEX', lease, ttl, status)
        else
            redis.call('HSET', prefix .. 'status', room, status)
            redis.call('DEL', lease)
        end
    end
    return {'ok'}
end

if op == 'join' then
    local owner, uuid, name, sid = ARGV[2], ARGV[3], ARGV[4], ARGV[5]
    local request, fingerprint = prefix .. 'request:' .. ARGV[6], ARGV[7]
    local ttl, replay = tonumber(ARGV[8]), tonumber(ARGV[9])
    local seen = redis.call('HMGET', request, 'fingerprint', 'sid')
    if seen[1] then
        if seen[1] ~= fingerprint then return {'conflict'} end
        local previous = redis.call('HGET', sessionkey(seen[2]), 'raw')
        if not previous then return {'missing'} end
        return {'ok', previous}
    end
    if redis.call('EXISTS', sessionkey(sid)) ~= 0 then return {'conflict'} end
    local target, definition, policy, best = nil, nil, nil, -1
    local duplicate, mismatch = false, false
    for i = 10, #ARGV, 6 do
        local room, capacity, after = ARGV[i], tonumber(ARGV[i+1]), ARGV[i+2] == '1'
        local online, holds = roomkey(room, 'online'), pendingSeats(room)
        if redis.call('HEXISTS', online, owner) == 1 or redis.call('ZSCORE', holds, owner) then
            duplicate = true
        elseif admits(roomStatus(room, ARGV[i+5] == '1'), after) then
            local occupied = redis.call('HLEN', online) + redis.call('ZCARD', holds)
            if occupied > 0 and redis.call('HGET', prefix .. 'policies', room) ~= ARGV[i+4] then
                mismatch = true
            elseif occupied < capacity and occupied > best then
                target, definition, policy, best = room, ARGV[i+3], ARGV[i+4], occupied
            end
        end
    end
    if not target then
        if duplicate then return {'already'} end
        if mismatch then return {'mismatch'} end
        return {'full'}
    end
    local raw = cjson.encode({room=cjson.decode(definition), player={uuid=uuid,name=name,sessionid=sid}})
    local deadline = now + ttl
    local sk, index, holds = sessionkey(sid), playerkey(owner), roomkey(target, 'holds')
    redis.call('HSET', prefix .. 'policies', target, policy)
    redis.call('HSET', sk, 'owner', owner, 'room', target, 'raw', raw, 'pending', '1')
    redis.call('PEXPIREAT', sk, deadline)
    redis.call('ZADD', holds, deadline, owner)
    redis.call('PEXPIRE', holds, ttl)
    redis.call('ZADD', index, deadline, sid)
    expirePlayerIndex(index)
    redis.call('HSET', request, 'fingerprint', fingerprint, 'sid', sid)
    redis.call('PEXPIRE', request, replay)
    return {'ok',raw}
end

if op == 'confirm' or op == 'leave' then
    local owner, sid = ARGV[2], ARGV[3]
    local sk, index = sessionkey(sid), playerkey(owner)
    local fields = redis.call('HMGET', sk, 'owner', 'room', 'raw', 'pending')
    if fields[1] ~= owner then
        if op == 'leave' then return {'ok',0} end
        return {'missing'}
    end
    local room, raw, pending = fields[2], fields[3], fields[4] == '1'
    local online, holds = roomkey(room, 'online'), pendingSeats(room)
    if op == 'leave' then
        if pending then
            redis.call('ZREM', holds, owner)
        elseif redis.call('HDEL', online, owner) == 1 then
            local count = redis.call('HINCRBY', prefix .. 'players', owner, -1)
            if count == 0 then redis.call('HDEL', prefix .. 'players', owner) end
            if redis.call('HLEN', online) == 0 then redis.call('SREM', prefix .. 'active-rooms', room) end
        end
        redis.call('DEL', sk)
        redis.call('ZREM', index, sid)
        expirePlayerIndex(index)
        return {'ok',1}
    end
    if pending then
        if not redis.call('ZSCORE', holds, owner) then return {'missing'} end
        local session = cjson.decode(raw)
        if not admits(roomStatus(room, session.room.requireHeartbeat), session.room.allowAfterJoin) then return {'full'} end
        redis.call('ZREM', holds, owner)
        redis.call('ZADD', index, '+inf', sid)
        redis.call('PERSIST', index)
        redis.call('HSET', sk, 'pending', '0')
        redis.call('PERSIST', sk)
        redis.call('HSET', online, owner, cjson.encode(session.player))
        redis.call('HINCRBY', prefix .. 'players', owner, 1)
        redis.call('SADD', prefix .. 'active-rooms', room)
    end
    return {'ok',raw}
end

if op == 'sessions' then
    local index, pending, server = playerkey(ARGV[2]), ARGV[3] == '1', ARGV[4]
    redis.call('ZREMRANGEBYSCORE', index, '-inf', now)
    local ids
    if pending then
        ids = redis.call('ZRANGEBYSCORE', index, '-inf', '(+inf')
    else
        ids = redis.call('ZRANGEBYSCORE', index, '+inf', '+inf')
    end
    local result = {'ok'}
    for _, sid in ipairs(ids) do
        local raw = redis.call('HGET', sessionkey(sid), 'raw')
        if raw and (not pending or cjson.decode(raw).room.server == server) then
            table.insert(result, raw)
        end
    end
    return result
end

if op == 'read' then
    local withPlayers, onlyAvailable, best = ARGV[2] == '1', ARGV[3] == '1', ARGV[4] == '1'
    local filter, requested, size = tonumber(ARGV[5]), tonumber(ARGV[6]), tonumber(ARGV[7])
    local statsOnly = ARGV[8] == '1'
    local rows, games, available, active, reserved = {}, 0, 0, 0, 0
    local activeRooms = {}
    for i = 9, #ARGV, 5 do
        local room, capacity, after = ARGV[i], tonumber(ARGV[i+1]), ARGV[i+2] == '1'
        local status = roomStatus(room, ARGV[i+4] == '1')
        if filter < 0 or filter == status then
            local online = redis.call('HLEN', roomkey(room, 'online'))
            local holds = redis.call('ZCARD', pendingSeats(room))
            if online + holds > 0 and redis.call('HGET', prefix .. 'policies', room) ~= ARGV[i+3] then
                return {'mismatch'}
            end
            local canJoin = admits(status, after) and online + holds < capacity
            if canJoin or not (onlyAvailable or best) then
                games, active, reserved = games + 1, active + online, reserved + holds
                if canJoin then available = available + 1 end
                if statsOnly and online > 0 then
                    table.insert(activeRooms,room)
                elseif not statsOnly then
                    table.insert(rows, {(i-9)/5+1, status, online, holds})
                end
            end
        end
    end
    local page = math.min(requested, math.max(1, math.ceil(games/size)))
    local players = 0
    if statsOnly then
        if #activeRooms == redis.call('SCARD', prefix .. 'active-rooms') then
            players = redis.call('HLEN',prefix .. 'players')
        else
            -- During a catalog change, removed rooms can still contain live
            -- sessions until Monitor sends their session-specific leaves.
            local seen = {}
            for _,room in ipairs(activeRooms) do
                for _,owner in ipairs(redis.call('HKEYS',roomkey(room,'online'))) do
                    if not seen[owner] then
                        seen[owner],players = true,players+1
                    end
                end
            end
        end
    end
    local result = {'ok',page,games,available,players,active,reserved}
    if statsOnly then return result end
    if best then
        table.sort(rows, function(a,b)
            local ac,bc = a[3]+a[4], b[3]+b[4]
            if ac == bc then return a[1] < b[1] end
            return ac > bc
        end)
    end
    for i = (page-1)*size+1, math.min(page*size, games) do
        local row = rows[i]
        if withPlayers then
            local online = roomkey(ARGV[9+(row[1]-1)*5], 'online')
            for _,value in ipairs(redis.call('HVALS',online)) do table.insert(row,value) end
        end
        table.insert(result,row)
    end
    return result
end
return redis.error_reply('unknown room operation')
