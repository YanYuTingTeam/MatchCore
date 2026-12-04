package main

import (
	"matchcore/internal/model"
	"strings"
)

func oldRoom(prefix string) []Field {
	return []Field{{prefix + "roomId / method", "string", "房间身份", "Redis 模式保留完整原始 Hash key；MOTD 模式为 motd:<address>。method 是 redis 或 motd。"}, {prefix + "address / serverName / arenaName", "string", "目标", "address 为 host:port；SLP 目标用已配置 serverName；Redis 目标看 arenaName。另一模式不适用的字段可能为空串。"}, {prefix + "mode / channel", "string", "来源信息", "Redis 分组模式和兼容消息频道；MatchCore 不会因此 PUBLISH；MOTD 房间这两项可为空串。"}, {prefix + "playerCount / maxPlayers", "integer", "采集值", "当前采集到的人数 / 上限，不包含新 API 的预留。"}, {prefix + "state / motd", "string", "采集值", "Redis 报告的状态或 SLP 的 ONLINE/OFFLINE；MOTD 是去颜色码后的文本，Redis 房间通常为空串。"}, {prefix + "collectedAt / expiresAt", "integer", "Unix 毫秒", "该房间记录的采集和失效时刻，可能早于整份快照过期；不是票据的有效期。"}}
}
func snapshotFields() []Field {
	return glue([]Field{{"schemaVersion / configVersion", "integer / string", "格式与配置版本", "schemaVersion 固定为 1。configVersion 是标准化分组定义的 SHA-256 小写 hex，不是采集序号。"}, {"collectedAt / expiresAt", "integer", "Unix 毫秒", "整份快照的采集/失效时间，默认有效期 15 秒，可配置。"}, {"groups", "Group[]", "本次返回的分组", "每个条目有 name、method；modes 与 joinableStates 是数组。"}, {"groups[].channel / .keyPrefix", "string", "Redis 源约束", "消息频道与原始 Hash 前缀；不适用时可为空。"}, {"groups[].serverFilter / .arenaExclude", "string[]", "整串 glob", "分别作用于 address 和 arenaName。空数组表示不加相应约束。"}, {"groups[].servers / .motdPatterns", "string[]", "SLP 规则", "配置声明的服务器名称与 MOTD 正则表达式。"}, {"groups[].rooms", "Room[]", "可省略", "该分组已采集房间（不只可加入的）。空时可能不发 rooms，调用方按空数组处理。"}}, oldRoom("rooms[]."))
}
func otherEndpoints() []Endpoint {
	snapshot, ticket := legacyExample()
	snapProblems := []Problem{{401, "unauthorized", "检查静态 Bearer、是否重复传 Authorization；不要使用新 API 的短期令牌。"}, {503, "data_unavailable", "此实例尚无完整快照或快照已过期。查采集器、原始数据与 Redis 写入；不要使用过期数据。"}, {405, "", "本路由要求 GET。ServeMux 的方法错误是普通 HTTP 响应，不保证业务 JSON。"}}
	var reads []Endpoint
	for _, v := range []struct{ id, title, path, summary, caller, note string }{{"groups", "读取全量分组快照", "/v1/groups", "一次读取旧版全部分组的配置和已采集房间。", "兼容型大厅或代理，需要版本一致的完整旧版视图时。", "用同一次返回的 configVersion 和 groups 一起解释房间。不要把来自不同刷新轮次的房间列表拼成一份快照。"}, {"servers", "读取单个分组快照", "/v1/groups/{group}/servers", "只保留目标分组，仍返回与全量接口相同的 Snapshot，而不是后端地址数组。", "兼容型代理或运维工具，已经知道 groups.yml 中的分组名时。", "一个有效但当前没有房间的组仍为 200；不存在的组为 404。若快照本身还不可用，先得到 503 而不是 404。"}} {
		e := Endpoint{ID: v.id, Title: v.title, Nav: v.title, Group: legacyGroup, Method: "GET", Path: v.path, Summary: v.summary, Caller: v.caller, Behavior: "从本进程最新的有效内存快照读取；不触发新一轮采集，不写票据。", Auth: "静态 Bearer", AuthText: legacyHeader, Output: snapshotFields(), Source: "`internal/httpapi/handler.go` 的 getSnapshot → `matching.Service.Snapshot`；输出模型在 `internal/model/model.go`。"}
		e.Request = commands(e, strings.ReplaceAll(e.Path, "{group}", "bw-solo"), nil, "使用旧版静态凭据读取")
		ex := snapshot
		if e.ID == "groups" {
			ex.Groups = append([]model.Group{{Name: "bw-motd", Method: "motd", Modes: []string{}, JoinableStates: []string{"ONLINE"}, ServerFilter: []string{}, ArenaExclude: []string{}, Servers: []string{"bw-example"}, MOTDPatterns: []string{"State: [1-2]"}}}, ex.Groups...)
		}
		e.Response = []Sample{{"200 · Snapshot 本体（示例配置版本、时间）", "JSON", pretty(ex)}}
		e.Specific = append([]Problem(nil), snapProblems...)
		e.Failure = "data_unavailable"
		if e.ID == "servers" {
			e.Specific = append(e.Specific, Problem{404, "group_not_found", "有效快照中不存在路径指定的分组。先查 /v1/groups，按返回的 name 精确请求。"})
			e.Failure = "group_not_found"
		}
		e.Notes = []string{v.note, "快照存在不等于每间房可加入：检查当前时间、房间 expiresAt、容量、joinableStates 和 MOTD 约束。单台 SLP 目标离线不一定导致整轮采集失败。", "这是只读请求，可以退避重试；实际选房应调 matches，由服务在票据写入成功后返回。"}
		if e.ID == "groups" {
			e.Related = []string{"servers", "matches", "readyz"}
		} else {
			e.Related = []string{"groups", "matches", "readyz"}
		}
		reads = append(reads, e)
	}
	m := Endpoint{ID: "matches", Title: "签发旧版匹配票据", Nav: "签发匹配票据", Group: legacyGroup, Method: "POST", Path: "/v1/matches", Summary: "根据有效快照选一个房间，为玩家写入 60 秒票据。返回的是 Ticket 本体，不是新 API 的 Session。", Caller: "旧版代理匹配模块，已有一名玩家和明确的玩法组时。", Behavior: "先在 Redis 按小写 UUID 写票，后返回成功；同玩家新票覆盖旧票，不锁座也不执行转服。", Auth: "静态 Bearer", AuthText: legacyHeader + " 同时发送 `Content-Type: application/json`。body 最大 16 KiB，只允许一个 JSON 对象，拒绝未知字段。", Source: "`internal/httpapi/handler.go` → `matching.Service.Match` → Redis SET；`internal/model/model.go` 定义 Ticket。"}
	m.Body = []Field{{"playerUuid", "string", "必填", "标准带连字符的十六进制 UUID，存储与返回规范为小写。注意不是形如 player.uuid 的嵌套字段。"}, {"group", "string", "必填", "groups.yml 的旧版分组名；1–64 个 ASCII 字母、数字、下划线或连字符，区分大小写。"}, {"arenaName", "string", "选填", "不超过 128 字节，不含逗号、CR/LF 或 NUL。优先匹配 arenaName 或 MOTD 的 serverName；未找到可用目标会回退同组其他房。"}}
	m.Request = commands(m, m.Path, obj{"playerUuid": sampleUUID, "group": "bw-solo", "arenaName": "arena1"}, "为测试玩家指定优先地图")
	m.Output = glue([]Field{{"schemaVersion", "integer", "固定 1", "旧票据结构版本。"}, {"token", "string", "玩家票据", "32 个随机字节编码为 64 位小写 hex；不是服务 Bearer。"}, {"playerUuid / group", "string", "票据归属", "规范化 UUID 和实际选房分组。"}, {"issuedAt / expiresAt", "integer", "Unix 毫秒", "在默认或自定义快照 TTL 下，票据均固定为 60 秒。"}, {"room", "Room", "匹配目标", "完整旧版 Room；不是新 API 的房间定义。"}}, oldRoom("room."))
	m.Response = []Sample{{"200 · Ticket 本体，token 与时间均为示例", "JSON", pretty(ticket)}}
	m.Specific = []Problem{{400, "bad_request", "请求格式/UUID/参数无效、超出 16 KiB 或媒体类型不对，旧版统一为 400。"}, {401, "unauthorized", "静态凭据缺失或不匹配。不要切换为新 API Bearer。"}, {404, "group_not_found", "格式正确但未配置该旧版组名。"}, {409, "no_room", "有效快照没有可加入目标；等房态或容量变化，而非用旧快照再次转服。"}, {503, "data_unavailable", "缺少有效快照、生成票据或写 Redis 失败；没有成功响应不能据此安排转服。"}, {405, "", "该路由只处理 POST；默认方法错误不保证 JSON。"}}
	m.Failure = "no_room"
	m.Notes = []string{"优先地图只是偏好，不是硬性约束。候选里先看 playerCount 最大值，并列时随机；与新 API 按在线加预留、平局稳定排序不同。", "旧协议没有 requestid。调用超时可能已经落票，盲目重试会覆写并可能选中其他目标；代理应在玩家维度串行并核对已签发票据，避免二次转服。", "MatchCore 不负责发布兼容消息、Connect、消费票据或游戏入房确认。不要拿玩家票据去调用新 API 的 confirm。"}
	m.Related = []string{"groups", "servers", "join"}
	var pub []Endpoint
	for _, v := range []struct{ id, title, path, summary, effect string }{{"healthz", "检查进程存活", "/healthz", "判断 HTTP 进程能否应答；Redis 或游戏子服离线不应让存活检查失败。", "不访问 Redis 或 SQL，无状态写入。"}, {"readyz", "检查 Redis 就绪", "/readyz", "在配置的超时内执行 Redis PING，判断基础数据连接是否可用。", "每次请求发出一次 PING，不写键；不运行匹配逻辑。"}, {"home", "查看服务状态首页", "/", "匿名 HTML 状态页；浏览器分别请求存活与就绪探针。", "首页处理器不访问存储。页面脚本在打开和点击刷新时读取两项探针。"}, {"docs", "打开文档站点", "/docs/", "以 HTML 打开本站，无需 API 密钥、Redis 或数据库查询。", "只返回二进制内嵌的静态资源；文档中的命令不会在浏览器内自动执行。"}} {
		e := Endpoint{ID: v.id, Title: v.title, Nav: v.path, Group: publicGroup, Method: "GET", Path: v.path, Summary: v.summary, Caller: "运维人员、部署探针或浏览器。", Behavior: v.effect, Auth: "免鉴权", AuthText: "无需服务凭据或 Content-Type 请求头。不要把部署密钥放入 URL。", Source: "`src/api/mux.go` 注册路由；`internal/httpapi/handler.go` 实现探针。"}
		e.Request = commands(e, e.Path, nil, "读取本机实例")
		e.Specific = []Problem{{405, "", "GET 路由也支持 HEAD；其他方法不属于此入口。方法错误不保证业务 JSON。"}}
		switch e.ID {
		case "healthz", "readyz":
			e.Output = []Field{{"code", "string", "直接位于顶层", "成功为 ok；与房间 API 的数字 code 不同，不存在 data、msg 或 logid。"}}
			e.Response = []Sample{{"200 · 探针通过", "JSON", pretty(obj{"code": "ok"})}}
			if e.ID == "healthz" {
				e.Notes = []string{"进程未监听、网络超时与 /healthz 返回业务 503 是两回事；此处理器一旦收到 GET 就返回 200。", "适合作 liveness，但不要将它作为 Redis、SQL 或某个小游戏可接人的就绪证明。"}
				e.Related = []string{"readyz", "home"}
			} else {
				e.Specific = append(e.Specific, Problem{503, "redis_unavailable", "在 MATCHCORE_REDIS_TIMEOUT 内 PING 未成功。检查地址、ACL、密码、TLS 与网络；恢复后重新探测。"})
				e.Failure = "redis_unavailable"
				e.Notes = []string{"默认超时 2 秒。该探针不验证 Lua/写权限、SQL 可用性、快照时效或子服容量；Redis 恢复后通常不必重启进程。", "不要在每次玩家请求前调用 readyz，避免额外 PING；发布验收应另跑一次隔离的房间或旧票据链路。"}
				e.Related = []string{"healthz", "stats", "groups"}
			}
		case "home", "docs":
			e.Source = "`src/api/mux.go` → `public/index.go`；HTML 由 Go embed 提供。"
			e.Output = []Field{{"Content-Type", "响应头", "text/html; charset=utf-8", "返回 HTML 文档，不能当 JSON 解码；HEAD 只取响应头。"}}
			if e.ID == "home" {
				e.Response = []Sample{{"200 · 页面内的状态项（HTML 节选）", "HTML", `<div><dt>HTTP 服务</dt><dd id="health">查询中</dd></div>`}}
				e.Notes = []string{"首页 HTML 可达不代表两项探针均正常。浏览器禁用 JavaScript 时，直接访问 /healthz 与 /readyz。", "服务端监控应读专用 JSON 探针，不要解析页面上渲染的中文状态。"}
				e.Related = []string{"healthz", "readyz", "docs"}
			} else {
				e.Response = []Sample{{"200 · 首页标题（HTML 节选）", "HTML", `<title>MatchCore 文档 · MatchCore Docs</title>`}}
				e.Specific = append(e.Specific, Problem{404, "", "请求了不存在的文档或资源；不是业务接口 not_found 信封。"})
				e.Notes = []string{"使用 /docs/ 进入，/docs 会重定向到带斜杠的规范入口。各接口有独立的 HTML 文件，可直接收藏或分发整份目录。", "在本地打开 public/docs/index.html 也能导航，离线分发时保留同目录的 HTML、CSS 和 JS。无需 CDN。"}
				e.Related = []string{"home", "healthz", "authorization"}
			}
		}
		pub = append(pub, e)
	}
	return append(append(reads, m), pub...)
}
