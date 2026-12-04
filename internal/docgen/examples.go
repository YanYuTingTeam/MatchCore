package main

import (
	"encoding/json"
	"fmt"
	"matchcore/internal/model"
	"matchcore/internal/roomstate"
	"strings"
)

type obj = map[string]any

const sampleUUID = "00000000-0000-4000-8000-000000000001"
const sampleSID = "0123456789abcdef0123456789abcdef"
const sampleReq = "example-join-001"
const stamp int64 = 1700000000000
const signatureBody = `import hashlib, hmac, json, os, secrets, time
from urllib.request import Request, urlopen

path, raw = "/v1/game/authorization", b"{}"
base = os.getenv("MATCHCORE_URL", "http://127.0.0.1:8080").rstrip("/")
stamp, nonce = str(time.time_ns() // 1_000_000), secrets.token_hex(16)
msg = "\n".join(("POST", path, stamp, nonce, hashlib.sha256(raw).hexdigest()))
sig = hmac.new(os.environ["SECURITY_SECRET"].encode(), msg.encode(), hashlib.sha256)
headers = {"Content-Type": "application/json", "X-MatchCore-Timestamp": stamp,
           "X-MatchCore-Nonce": nonce, "X-MatchCore-Signature": sig.hexdigest()}
with urlopen(Request(base+path, data=raw, headers=headers, method="POST"), timeout=5) as r:
    print(json.load(r)["data"]["token"])` // stdout is captured in the shell assignment below
const psSign = `$base = if ($env:MATCHCORE_URL) { $env:MATCHCORE_URL.TrimEnd('/') } else { 'http://127.0.0.1:8080' }
$path = '/v1/game/authorization'
$utf8 = [Text.Encoding]::UTF8
$body = $utf8.GetBytes('{}')
$ts = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds().ToString()
$nonce = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(16)).ToLowerInvariant()
$hash = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($body)).ToLowerInvariant()
$msg = [string]::Join([char]10, [string[]]@('POST',$path,$ts,$nonce,$hash))
$mac = [Security.Cryptography.HMACSHA256]::new($utf8.GetBytes($env:SECURITY_SECRET))
try { $sig = [Convert]::ToHexString($mac.ComputeHash($utf8.GetBytes($msg))).ToLowerInvariant() } finally { $mac.Dispose() }
$h = @{'X-MatchCore-Timestamp'=$ts; 'X-MatchCore-Nonce'=$nonce; 'X-MatchCore-Signature'=$sig}
$auth = Invoke-RestMethod -Method Post -Uri "$base$path" -Headers $h -ContentType 'application/json' -Body $body
$env:GAME_TOKEN = $auth.data.token`

func idExample() obj { return obj{"uuid": sampleUUID, "name": "Steve"} }
func playerExample() roomstate.Player {
	return roomstate.Player{UUID: sampleUUID, Name: "Steve", SessionID: sampleSID}
}
func definition() roomstate.Definition {
	return roomstate.Definition{Proxy: "0", Group: "bedwars", Game: "arena1", Server: "bw-01", Name: "Arena 1", Describe: "双人起床战争", MinPlayer: 2, MaxPlayer: 16, RequireHeartbeat: true}
}
func session() roomstate.Session {
	return roomstate.Session{Player: playerExample(), Room: definition()}
}
func room(status, online, reserved int) roomstate.Room {
	return roomstate.Room{Definition: definition(), Status: status, Online: online, Reserved: reserved, Players: []roomstate.Player{}}
}
func gameJSON(data any) string {
	return pretty(struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data any    `json:"data"`
		Log  string `json:"logid"`
		T    int64  `json:"t"`
	}{0, "", data, "00112233445566778899aabb", stamp})
}
func gameExample(label string, data any) Sample { return Sample{label, "JSON", gameJSON(data)} }

var filters = []Field{
	{"proxy", "string[]", "选填", "代理标识，精确匹配。默认模式的代理是字符串 `\"0\"`，不是数字 0。"},
	{"group", "string[]", "选填", "分组或其父组；`bedwars` 同时命中 `bedwars/duo`，不匹配 `bedwars2`。"},
	{"game", "string[]", "选填", "匹配房间文件名（不带扩展名），不是展示名。不同组可存在同名房。"},
	{"server", "string[]", "选填", "精确匹配代理配置里的后端服名，如 `bw-01`，不是 IP。"},
}
var listQuery = []Field{
	{"player", "boolean", "默认 true", "只接受小写 `true` / `false`。false 不返回成员明细，但不影响计数；players 仍为数组。"},
	{"t", "integer", "默认 min(10, GAMES_PAGE_MAX)", "每页 1 至 `GAMES_PAGE_MAX`（配置默认 100）；超过上限返回 400，不会自动截短。"},
	{"p", "integer", "默认 1", "从 1 开始；大于末页则返回实际末页，空结果为第 1 页。"},
	{"status", "integer 或 null", "默认不限", "0 等待、1 进行中、2 关闭、3 离线。省略或传查询值 `null` 表示不限；不接受多个同名参数。"},
}

func who(withSID bool) []Field {
	a := []Field{{"player", "object", "必填", "嵌套玩家对象。身份是 UUID 与名字这一对，不是仅按 UUID 查找。"}, {"player.uuid", "string", "必填", "8-4-4-4-12 格式的十六进制 UUID；服务端规范化为小写。"}, {"player.name", "string", "必填", "原样区分大小写、无首尾空白或控制字符；非空，UTF-8 最多 64 字节。"}}
	if withSID {
		return append(a, Field{"player.sessionid", "string", "必填", "32 位小写十六进制，传本次 join 返回的真实值；不是房间名或服务令牌。"})
	}
	return append(a, Field{"player.sessionid", "—", "不传", "这是身份查询或新预留，不接受已有的非空 sessionid。"})
}
func glue(groups ...[]Field) []Field {
	var out []Field
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}
func defFields(path string) []Field {
	return []Field{{path + ".proxy / .group / .game", "string", "房间主键", "按顺序组成唯一标识；三项都是字符串。"}, {path + ".server / .name / .describe", "string", "房间定义", "分别是目标代理后端名、展示名和说明；多行说明以换行分隔。"}, {path + ".minplayer / .maxplayer", "integer", "房间定义", "最小开局人数 / 最大席位。minplayer 不拦截首位玩家。"}, {path + ".allowAfterJoin / .requireHeartbeat", "boolean", "房间定义", "进行中是否可补位 / 首次上报前是否默认离线。requireHeartbeat 为 false 时可省略。"}}
}
func sessionFields(prefix string) []Field {
	return glue([]Field{{prefix + "player", "object", "玩家会话", "含 `uuid`、`name`、`sessionid`，三个值应一起保存。"}, {prefix + "room", "object", "预留时的定义", "不是实时 Room；不含人数或 status。转服前核对 room.server 及三元组。"}}, defFields(prefix+"room"))
}
func pageFields() []Field {
	return glue([]Field{{"page", "integer", "实际页码", "即使请求越界也返回有效页码，空结果为 1。"}, {"games / available", "integer", "分页前", "本操作条件下的房间总数 / 可加入总数。available 和 best 操作中二者相等。"}, {"game", "Room[]", "当前页", "注意字段名为单数 `game`；未命中时 `[]`。"}, {"game[].status", "integer", "房态", "0 等待 / 1 进行中 / 2 关闭 / 3 离线。"}, {"game[].online / .reserved", "integer", "席位", "已确认人数 / 尚未到期的预留人数；容量的已用量是两者相加。"}, {"game[].players", "Player[]", "已确认", "每项含 uuid、name、sessionid，按 sessionid 排序。player=false 或无人时返回 `[]`。"}}, defFields("game[]"))
}

const gameHeader = "各发一份 `Content-Type: application/json` 与 `Authorization: Bearer <GAME_TOKEN>`。GAME_TOKEN 是 authorization 返回的短期令牌，不是 SECURITY_SECRET。只接受单个 JSON 对象，最大 64 KiB，拒绝未知字段。"
const gameSource = "`internal/gameapi/rooms.go` → `internal/roomstate/store.go` → `internal/roomstate/state.lua`"
const legacyHeader = "需要一份 `Authorization: Bearer <MATCHCORE_API_TOKEN>`，使用运维配置的静态令牌，不是新 API 的 GAME_TOKEN。"

func game(id, title, group, summary, caller, effect string) Endpoint {
	return Endpoint{ID: id, Title: title, Nav: id, Group: group, Method: "POST", Path: "/v1/game/" + id, Summary: summary, Caller: caller, Behavior: effect, Auth: "短期 Bearer", AuthText: gameHeader, Source: gameSource}
}
func isGame(e Endpoint) bool { return strings.HasPrefix(e.Path, "/v1/game/") }
func problems(e Endpoint) []Problem {
	var p []Problem
	p = append(p, e.Specific...)
	if isGame(e) {
		for _, v := range []Problem{{400, "bad_request", "检查本页字段、查询参数和 JSON；修正后再发。"}, {401, "unauthorized", "令牌缺失、无效或过期；使用新的签名换发，勿把服务端密钥直接当成 Bearer。"}, {405, "method_not_allowed", "只允许 POST；响应头 Allow 为 POST。"}, {413, "body_too_large", "请求超过 64 KiB。缩小实际发送的字节数。"}, {415, "unsupported_media_type", "Content-Type 必须是 application/json。"}, {503, "data_unavailable", "Redis 或内部状态不可用。排查后有限退避；不要把失败响应当作已完成操作。"}} {
			exists := false
			for _, s := range p {
				if s.Status == v.Status && s.Code == v.Code {
					exists = true
				}
			}
			if !exists {
				p = append(p, v)
			}
		}
	}
	return p
}
func errorExample(e Endpoint) string {
	if e.Failure == "" {
		return ""
	}
	for _, v := range problems(e) {
		if v.Code == e.Failure {
			if isGame(e) {
				return pretty(obj{"code": v.Status, "msg": v.Code, "data": nil, "logid": "00112233445566778899aabd", "t": stamp})
			}
			return pretty(obj{"code": v.Code})
		}
	}
	panic("no documented error for " + e.ID)
}

// Examples substitute credentials only in the calling shell. No request runs from the docs UI.
func commands(e Endpoint, path string, body any, label string) []Sample {
	head := ""
	var ps []string
	ps = append(ps, `$base = if ($env:MATCHCORE_URL) { $env:MATCHCORE_URL.TrimEnd('/') } else { 'http://127.0.0.1:8080' }`)
	if isGame(e) || e.Group == legacyGroup {
		key := "GAME_TOKEN"
		if !isGame(e) {
			key = "MATCHCORE_API_TOKEN"
		}
		head += fmt.Sprintf(" \\\n  -H \"Authorization: Bearer ${%s:?请先设置 %s}\"", key, key)
		ps = append(ps, fmt.Sprintf(`$headers = @{ Authorization = "Bearer $env:%s" }`, key))
	}
	curl := fmt.Sprintf(`curl -sS -X %s "${MATCHCORE_URL:-http://127.0.0.1:8080}%s"`, e.Method, path) + head
	tail := ""
	if head != "" {
		tail = " -Headers $headers"
	}
	if body != nil {
		bodyJSON := pretty(body)
		raw, _ := json.Marshal(body)
		short := string(raw)
		delim := "'JSON'"
		if strings.Contains(bodyJSON, sampleSID) {
			bodyJSON = strings.ReplaceAll(bodyJSON, sampleSID, `${SESSION_ID:?请设置本次 join 返回的 SESSION_ID}`)
			short = strings.ReplaceAll(short, sampleSID, "SESSION_FROM_JOIN")
			delim = "JSON"
		}
		if strings.Contains(bodyJSON, sampleReq) {
			bodyJSON = strings.ReplaceAll(bodyJSON, sampleReq, `${REQUEST_ID:?请先为本次操作设置 REQUEST_ID}`)
			short = strings.ReplaceAll(short, sampleReq, "REQUEST_FROM_CALLER")
			delim = "JSON"
		}
		curl += " \\\n  -H 'Content-Type: application/json' --data-binary @- <<" + delim + "\n" + bodyJSON + "\nJSON"
		ps = append(ps, "$body = '"+short+"'")
		if strings.Contains(short, "SESSION_FROM_JOIN") {
			ps = append(ps, `$payload = $body | ConvertFrom-Json; $payload.player.sessionid = $env:SESSION_ID`, `$body = $payload | ConvertTo-Json -Depth 8 -Compress`)
		}
		if strings.Contains(short, "REQUEST_FROM_CALLER") {
			ps = append(ps, `$payload = $body | ConvertFrom-Json; $payload.requestid = $env:REQUEST_ID`, `$body = $payload | ConvertTo-Json -Depth 8 -Compress`)
		}
		tail += " -ContentType 'application/json' -Body ([Text.Encoding]::UTF8.GetBytes($body))"
	}
	call := "Invoke-RestMethod"
	if e.ID == "home" || e.ID == "docs" {
		call = "Invoke-WebRequest"
	}
	ps = append(ps, call+" -Method "+e.Method+" -Uri \"$base"+path+"\""+tail)
	return []Sample{{label + " · cURL", "Bash", curl}, {label + " · PowerShell", "PowerShell 7", strings.Join(ps, "\n")}}
}

func legacyExample() (model.Snapshot, model.Ticket) {
	r := model.Room{RoomID: "bedwars:solo:127.0.0.1:25565:arena1", Method: "redis", Address: "127.0.0.1:25565", ArenaName: "arena1", Mode: "solo", Channel: "bedwars:match", PlayerCount: 2, MaxPlayers: 8, State: "WAITING", CollectedAt: stamp, ExpiresAt: stamp + 15000}
	g := model.Group{Name: "bw-solo", Method: "redis", Modes: []string{"solo"}, JoinableStates: []string{"WAITING"}, Channel: r.Channel, KeyPrefix: "bedwars:", ServerFilter: []string{}, ArenaExclude: []string{}, Servers: []string{}, MOTDPatterns: []string{}, Rooms: []model.Room{r}}
	return model.Snapshot{SchemaVersion: model.SchemaVersion, ConfigVersion: strings.Repeat("b", 64), CollectedAt: stamp, ExpiresAt: stamp + 15000, Groups: []model.Group{g}}, model.Ticket{SchemaVersion: model.SchemaVersion, Token: strings.Repeat("a", 64), PlayerUUID: sampleUUID, Group: g.Name, Room: r, IssuedAt: stamp, ExpiresAt: stamp + model.TicketTTL.Milliseconds()}
}
