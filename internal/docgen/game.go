package main

import (
	"matchcore/internal/roomstate"
	"strings"
)

func gameEndpoints() []Endpoint {
	a := game("authorization", "换取服务令牌", authGroup, "可信插件用共享密钥签名，换取访问房间 API 的短期 Bearer。", "大厅、代理插件或子服，在第一次业务请求前、令牌临期或过期时。", "原子写入一次性 nonce 和记有 TTL 的令牌；不读写玩家席位。")
	a.Auth = "HMAC-SHA256"
	a.AuthText = "仅此接口不需要 Bearer。设置 `Content-Type: application/json` 和以下三个唯一请求头；签名必须使用实际发送的字节。"
	a.Request = []Sample{{"在受信任终端运行；先把与服务一致的 SECURITY_SECRET 注入环境，令牌捕获在变量内", "Bash + Python 3", "export GAME_TOKEN=\"$(python3 - <<'PY'\n" + signatureBody + "\nPY\n)\""}, {"同一操作；需要 PowerShell 7.2+，令牌不打印到终端", "PowerShell 7.2+", psSign}}
	a.Output = []Field{{"token", "string", "64 个小写 hex 字符", "32 个随机字节编码，不是 JWT，不解析、不输出日志。后续放入唯一 Authorization 头。"}, {"expiresAt", "integer", "Unix 毫秒", "到期时刻，不是可等待的秒数。GAMES_TOKEN_EXPIRE 默认 3000 毫秒。"}}
	a.Response = []Sample{gameExample("200 · 示例令牌与时间不可用于线上", obj{"token": strings.Repeat("a1", 32), "expiresAt": stamp + 3000})}
	a.Specific = []Problem{{401, "unauthorized", "时间戳超窗、nonce 重用、签名头重复/格式错误或 MAC 不匹配。校准时钟，按实际 body 重新签名，并使用全新 nonce。"}, {400, "bad_request", "即使签名正确，请求仍必须是空 JSON 对象且没有查询参数。"}, {503, "data_unavailable", "Redis 无法原子记录 nonce 与令牌；不要假设已经获得可用令牌。恢复后重新签名申请。"}}
	a.Failure = "unauthorized"
	a.Notes = []string{"同库同前缀的实例共享防重放记录。nonce 保留 61 秒，时钟允许误差 ±30 秒；不同实例不能分别接受同一个 nonce。", "请求超时且令牌没有收到：不要重发原签名，用新 nonce 重新授权。鉴权本身不是玩家身份校验，也没有按房间或读写分配权限。", "保护共享密钥并使用受控 HTTPS。下面各业务页的 `GAME_TOKEN` 是调用端变量，不是 MatchCore 配置项；默认寿命只有 3 秒，交互调试时紧挨着业务请求换发。", "固定对拍向量见 `TestSignedAuthorizationAndSharedExpiry`；不要在生产使用固定时间、nonce 或测试密钥。"}
	a.Related = []string{"info", "join", "healthz"}
	a.Source = "`internal/gameapi/auth.go`：`sign`、`authorize`、`authenticate`；跨副本测试 `internal/gameapi/handler_test.go`。"

	var lists []Endpoint
	for _, entry := range []struct{ id, title, summary, reason, ordering string }{{"info", "查询房间信息", "按目录与实时状态列出房间，包括满房、关闭和离线的房间。", "管理面板、排障脚本或大厅，需要知道为什么某间房没有出现在可加入列表时。", "按 proxy、group、game 的字符串升序返回。可以用 status=3 定位离线房；新目录中 requireHeartbeat=true 的房第一次上报前也会在此处出现。"}, {"available", "查询可加入房间", "只列出当前仍准许进入且有余位的房间；不会为读取者保留名额。", "大厅选房菜单，希望排除满房、关闭和离线的目标时。", "顺序仍是 proxy、group、game 升序，不按剩余名额排序。查正在进行但允许补位的房，可用 status=1；status=2 或 3 的可加入列表为空是正常结果。"}, {"best", "按占用人数选房", "将可加入房间按已占席位数降序排列，用于展示最容易凑齐人数的房间。", "推荐列表或匹配预览；真正分配名额必须另调 join。", "按 online + reserved 降序；并列按 proxy、group、game 字符串升序。不是按剩余空位最多优先。t=1 取第一页时仍返回 Page，而不是裸 Room。"}} {
		e := game(entry.id, entry.title, roomGroup, entry.summary, entry.reason, "不创建预留、不更新房态或在线人数；读取时会清理过期预留索引。")
		e.Body = filters
		e.Query = listQuery
		e.Output = pageFields()
		query := "?player=false&t=10&p=1"
		opt := obj{"proxy": []string{"0"}, "group": []string{"bedwars"}}
		if e.ID == "best" {
			query = "?player=false&t=1&p=1"
		}
		e.Request = commands(e, e.Path+query, opt, "筛选 bedwars，省略成员明细")
		r := room(0, 2, 1)
		avail := 1
		if e.ID == "info" {
			r = room(3, 0, 0)
			avail = 0
		}
		e.Response = []Sample{gameExample("200 · 对应页面（示例时间与人数）", roomstate.Page{Page: 1, Games: 1, Available: avail, Game: []roomstate.Room{r}})}
		e.Specific = []Problem{{400, "bad_request", "筛选维度必须是字符串数组；检查 p、t、status 和 player 是否在范围内，以及是否有重复或未知查询参数。"}, {503, "data_unavailable", "若 Redis 可达仍报错，检查活动房间在各实例的 server、maxplayer、allowAfterJoin 配置是否一致。"}}
		e.Failure = "bad_request"
		e.Notes = []string{entry.ordering, "相同字段内任一值匹配即可，字段之间取交集；不传或给空数组表示不限。无命中仍是 200：page=1、games=0、available=0、game=[]。", "可加入条件为等待，或进行中且 allowAfterJoin=true，同时 online + reserved < maxplayer。一次响应的计数与当前页来自同次 Redis 读取，下一次查询可能已变化。"}
		e.Related = []string{"join", "status", "stats"}
		lists = append(lists, e)
	}
	status := game("status", "上报房间状态", roomGroup, "按精确房间标识写入状态，可更新单房或原子更新一批房间。", "实际掌握游戏阶段的子服或受信任的上报服务，启动、切换阶段及心跳续租时。", "写房态。带 ttlms 是新租约；省略则写入持久状态并取消旧租约，不会释放玩家会话。")
	status.Body = []Field{{"proxy / group / game", "string", "单房必填", "三个精确值。group 不展开子组，game 是文件名；不是列表筛选数组。"}, {"status", "integer", "单房必填", "0 等待、1 进行中、2 关闭、3 离线。0 是有效值，不要把它省略。"}, {"rooms", "object[]", "与单房二选一", "1–100 项。每项只含 proxy、group、game、status，字段与单房相同；同一三元组不可重复。不要同时传顶层单房字段。"}, {"ttlms", "integer", "选填 · 1–86400000", "整批共用，单位毫秒。显式 0、负数、null 或浮点不是永久状态；要持久写入就省略该字段。"}}
	report := obj{"proxy": "0", "group": "bedwars", "game": "arena1", "status": 0}
	status.Request = commands(status, status.Path, obj{"proxy": "0", "group": "bedwars", "game": "arena1", "status": 0, "ttlms": 30000}, "单房续报：等待，租期 30 秒")
	status.Request = append(status.Request, Sample{"批量写入同一路径；延用相同 Bearer 与 JSON 请求头", "JSON · body", pretty(obj{"rooms": []obj{report}, "ttlms": 30000})})
	status.Output = []Field{{"status", "integer", "仅单房", "回显此次写入的状态；不是状态查询，也不返回旧值。"}, {"updated", "integer", "仅批量", "本批成功提交的房间条目数。即便只有一项，传 rooms 就返回 updated。"}}
	status.Response = []Sample{gameExample("200 · 单房形式", obj{"status": 0}), gameExample("200 · 批量形式", obj{"updated": 1})}
	status.Specific = []Problem{{400, "bad_request", "重复房、空数组、批量与单房混用、非法状态/租期或字段缺失。修正整批。"}, {404, "not_found", "至少一间房不在此实例目录中；已校验的其他条目不会部分提交。"}}
	status.Failure = "not_found"
	status.Notes = []string{"租期内续报；租约过期一律回退为离线 3。首次无报告时是否默认离线才由 requireHeartbeat 决定。", "重复上报同一带租期状态会重新计时，并非无副作用。没有事件序号或 CAS；重试前读当前游戏阶段，避免延迟的老阶段覆盖新阶段。", "即使房间离线，已确认的 session 不会自动清除。不要用 status 代替玩家 offline。"}
	status.Related = []string{"info", "available", "offline"}
	status.Source = "`internal/gameapi/status.go` → `Store.SetStatuses` → `state.lua` 的 status 分支。"
	stats := game("stats", "读取房间统计", roomGroup, "一次读取当前目录内的可用房、去重玩家数、已确认会话数和预留数。", "监控或运营面板；要查看当前已确认成员总量，而不是某个房间详情时。", "只返回汇总，不返回玩家身份；可能清理已过期的预留索引。")
	stats.Request = commands(stats, stats.Path, obj{}, "读取全目录统计")
	stats.Output = []Field{{"games", "integer", "房间数", "当前实例目录中的全部房间，含离线或关闭的房间。"}, {"available", "integer", "房间数", "当前满足准入条件且仍有余位的房间个数，不是空位总数。"}, {"players", "integer", "玩家数", "当前目录已确认成员按 (小写 UUID, 原样 name) 去重。未确认玩家不计入。"}, {"sessions", "integer", "成员关系数", "已确认的房间成员关系。同一玩家在两间房分别确认，计 2 个会话。"}, {"reserved", "integer", "席位数", "未确认且未过期的预留；confirm 后从此计数移至 sessions。"}}
	stats.Response = []Sample{gameExample("200 · 同一玩家在两间房分别确认", roomstate.Stats{Games: 3, Available: 2, Players: 1, Sessions: 2, Reserved: 1})}
	stats.Specific = []Problem{{400, "bad_request", "本接口不接受筛选条件、分页或批次；必须发送 {}。查指定范围改用 info。"}, {503, "data_unavailable", "无法读取一致的计数，或活动房策略不一致。不要把异常映射为全网零在线。"}}
	stats.Failure = "data_unavailable"
	stats.Notes = []string{"这是房间目录口径，不是整个 Minecraft 群组服的人数。刚变更目录时，已移除房间的会话可能仍能按 sessionid 清理，但不应把它们算作当前目录成员。", "读操作可在恢复后退避重试；两次读取间有玩家动作时，数值不必相同。"}
	stats.Related = []string{"info", "player", "online"}
	stats.Source = "`internal/gameapi/handler.go` → `Store.Stats` → `state.lua` 的 read 分支。"

	join := game("join", "预留一个房间席位", sessionGroup, "为一名玩家从候选房间中原子预留一个席位。返回目标子服和本次会话 ID，并不表示玩家已经进房。", "大厅或匹配插件处理一次玩家点击时。成功后由调用方请求代理转服。", "立即增加 reserved；预留有效期 30 秒。只有目标服 confirm 后才计入 online。")
	join.Body = glue(who(false), []Field{{"requestid", "string", "必填 · 1–128 字节", "每个逻辑操作一个 ID，不含控制字符。网络结果不明时复用原值；建议客户端在第一次请求前生成 UUID 并保存。"}}, filters)
	join.Query = []Field{{"player", "boolean", "选填", "只接受小写 true 或 false，仅为兼容；不会改变返回的 Session。不能传 p、t 或 status。"}}
	join.Request = commands(join, join.Path, obj{"player": idExample(), "group": []string{"bedwars"}, "game": []string{"arena1"}, "requestid": sampleReq}, "发送预留请求；同次重试沿用原 REQUEST_ID")
	join.Request = append([]Sample{{"每次新的玩家操作只执行一次；同一次重试不要重新生成", "Bash", `export REQUEST_ID="$(python3 -c 'import uuid; print(uuid.uuid4())')"`}, {"PowerShell 对应写法；同一次重试保留此值", "PowerShell 7", `$env:REQUEST_ID = [guid]::NewGuid().ToString()`}}, join.Request...)
	join.Output = sessionFields("")
	join.Response = []Sample{gameExample("200 · 保存 data.player 和目标 data.room.server", session())}
	join.Specific = []Problem{{400, "bad_request", "检查 requestid、身份对象与筛选字段。新预留不要带已有的 sessionid。"}, {409, "no_room", "无候选，或候选不准入、已满。不要尝试凭列表旧值直接转服。"}, {409, "already_joined", "当没有可选新房且候选里已有该玩家成员或预留时返回；查 player 或 pending。"}, {409, "request_conflict", "曾成功使用该玩家和同一 requestid，但本次候选集合不同；不要悄悄换 ID 重试未知结果。"}, {404, "session_not_found", "重放曾成功的预留，但对应会话已过期或已释放。在幂等窗口内不会重新占座。"}}
	join.Failure = "no_room"
	join.Notes = []string{"同一 Redis Lua 调用内选择在线数加预留数最高的可加入房，平局按 proxy/group/game 升序；跳过玩家已经预留或在线的房。允许同一玩家分别进入不同房间。", "幂等键按玩家身份与 requestid 区分；候选指纹基于筛选后的房间集合。成功记录保留 24 小时，重放不会延长 30 秒预留；若仍有效则取回原会话。", "超时：以原身份、筛选条件和 requestid 重试。成功后取 data.player.sessionid，保存为调用端 SESSION_ID；后面的 confirm、online、leave、offline 示例使用它，而不是示意值。"}
	join.Related = []string{"best", "pending", "confirm", "leave"}

	ss := sessionEndpoints()
	out := []Endpoint{a}
	out = append(out, lists...)
	out = append(out, status, stats, join)
	return append(out, ss...)
}

func sessionEndpoints() []Endpoint {
	pending := game("pending", "查找本服待确认预留", sessionGroup, "用玩家身份和本服名找出仍有效、尚未确认的预留。", "目标子服收到玩家连接后，用自己的代理后端名恢复目标，不相信客户端自报房间。", "只查预留；不会确认、续期或增加在线人数。")
	pending.Body = glue(who(false), []Field{{"server", "string", "必填", "非空，精确比较 room.server；不是 server 数组、地址或房间主键。"}})
	pending.Request = commands(pending, pending.Path, obj{"player": idExample(), "server": "bw-01"}, "按本服名查待处理预留")
	pending.Output = glue([]Field{{"sessions", "Session[]", "待确认", "仅此玩家、此子服、未到期的预留。未命中返回空数组；不要假定最多一个。"}}, sessionFields("sessions[]."))
	pending.Response = []Sample{gameExample("200 · 目标服找到一个有效预留", obj{"sessions": []roomstate.Session{session()}})}
	pending.Specific = []Problem{{400, "bad_request", "server 缺失或为空、玩家身份格式错误，或查询身份带了已有的 sessionid。"}}
	pending.Failure = "bad_request"
	pending.Notes = []string{"无匹配返回 200 和 sessions:[]，不是 404。已确认的会话在 player 中可见，不再出现在 pending。", "返回多个目标时核对 room.proxy/group/game 与当前游戏以及玩家，不能盲选第一项。找到了预留仍须等游戏实际入房，再用其完整 player 调 confirm。"}
	pending.Related = []string{"join", "confirm", "player"}
	conf := game("confirm", "确认玩家已入房", sessionGroup, "将仍有效的预留转换为已确认的房间成员。可安全重复确认同一会话。", "目标子服已核对 room.server 与游戏，并确认玩家实际进入时。", "同一原子操作中移除预留、增加在线人数；确认后成员关系不再自动过期。")
	conf.Body = who(true)
	conf.Request = commands(conf, conf.Path, obj{"player": playerExample()}, "用此次 join 返回的身份与 SESSION_ID 确认")
	conf.Output = sessionFields("")
	conf.Response = []Sample{gameExample("200 · 初次与重复确认均返回原会话", session())}
	conf.Specific = []Problem{{404, "session_not_found", "玩家身份不匹配、30 秒预留过期或会话已离开。查 pending/player 对账，不要自行补记在线。"}, {409, "no_room", "预留仍存在但房态已关闭、离线或不再允许补位；失败不等于已释放，可 leave 或等预留到期。"}}
	conf.Failure = "session_not_found"
	conf.Notes = []string{"confirm 会重新检查房态，不重新匹配房间。确认时不接受 room 或 server 字段来改目标；目标是 join 时绑定的房间。", "超时可用原身份、原 sessionid 再确认；只要已确认且仍存在，不会重复加人。已释放则是 404，不要把新的玩家会话 ID 拿来重放旧确认。"}
	conf.Related = []string{"pending", "online", "leave"}
	pl := game("player", "列出玩家已确认会话", sessionGroup, "查询某个玩家目前已确认的所有房间成员关系。", "大厅、子服或 Monitor 需要做多房间对账时，只有身份而不知道 sessionid。", "只读；不会查未确认预留，也不会主动从 Minecraft 获取在线状态。")
	pl.Body = who(false)
	pl.Request = commands(pl, pl.Path, obj{"player": idExample()}, "查看该玩家全部已确认房间")
	pl.Output = glue([]Field{{"sessions", "Session[]", "已确认", "可能有零个、一个或多个，不按当前代理或游戏服隐式过滤。"}}, sessionFields("sessions[]."))
	pl.Response = []Sample{gameExample("200 · 玩家有一个已确认会话", obj{"sessions": []roomstate.Session{session()}})}
	pl.Specific = []Problem{{400, "bad_request", "只传身份；非空 server 或 sessionid 不属于本次查询。"}}
	pl.Failure = "bad_request"
	pl.Notes = []string{"同一玩家在游戏房与广播房可同时在线，不要取 sessions[0] 作为唯一目标。无成员（包括只有待确认预留的情况）返回 200 与 sessions:[]。", "按原样 name 和规范化 UUID 查；大小写变化的名字可能对应另一身份。返回的是预留时的房间定义，目录被删不代表会话已离开。"}
	pl.Related = []string{"pending", "online", "offline"}
	on := game("online", "核验指定在线会话", sessionGroup, "检查指定 sessionid 是否仍是该玩家已确认的会话，成功返回该会话。", "目标服或 Monitor 已有完整 player，希望核验一条特定的成员关系时。", "只读。不是上线通知，不会把 pending 转为在线，也不会续房态心跳。")
	on.Body = who(true)
	on.Request = commands(on, on.Path, obj{"player": playerExample()}, "核对一次已确认的会话")
	on.Output = sessionFields("")
	on.Response = []Sample{gameExample("200 · 指定会话仍在线", session())}
	on.Specific = []Problem{{404, "session_not_found", "sessionid 属于预留而非已确认会话、已经释放、身份不符或不存在。查 pending / player 再决定下一步。"}}
	on.Failure = "session_not_found"
	on.Notes = []string{"同一玩家在其他房间在线不能让这里的旧 sessionid 返回 200。未知或未确认均以 404 表达，不返回布尔 false。", "查询可重试；断线可能恰好发生在两次查询之间。不要仅凭一次 online 成功就再次执行转服或确认。"}
	on.Related = []string{"player", "confirm", "offline"}
	var exits []Endpoint
	for _, v := range []struct{ id, title, summary, caller, note string }{{"leave", "释放指定席位或会话", "取消有效预留，或从已确认的房间中移除指定成员。", "玩家主动退出、转服失败或大厅放弃预留时。", "玩家取消匹配时，即使尚未 confirm 也可立即释放席位，无需等待 30 秒。"}, {"offline", "处理玩家断线", "按掉线事件携带的原会话释放预留或成员；不能按玩家名字整批下线。", "子服断线监听器或完成实际成员核对的 Monitor。", "应在断线事件发生时保存原 player。不要稍后查询玩家的最新 sessionid 替换它，否则迟到通知会清理错误的会话。"}} {
		e := game(v.id, v.title, sessionGroup, v.summary, v.caller, "释放这一会话的占用；其他房间或同一玩家新建的会话不受影响。")
		e.Body = who(true)
		e.Request = commands(e, e.Path, obj{"player": playerExample()}, "仅释放 SESSION_ID 对应的成员关系")
		e.Output = []Field{{"removed", "boolean", "是否产生变更", "true：实际移除一项预留或在线会话；false：未找到与身份相符的会话，或已清理。两者都是 200。"}}
		e.Response = []Sample{gameExample("200 · 首次成功释放", obj{"removed": true}), gameExample("200 · 重复事件或预留已过期", obj{"removed": false})}
		e.Specific = []Problem{{400, "bad_request", "sessionid 缺失/不是 32 位小写 hex 或身份格式不正确。格式有效但不匹配会得到 200 removed:false。"}}
		e.Failure = "bad_request"
		e.Notes = []string{v.note, "leave 和 offline 调用同一释放逻辑；两者都不负责把玩家踢出服务器、不更改房间 status。超时可用完全相同的 player 重试。", "false 说明本次没有移除，不是数据服务故障。不要为得到 true 遍历或移除这个玩家的其他会话。"}
		e.Related = []string{"join", "player", "online"}
		exits = append(exits, e)
	}
	return append([]Endpoint{pending, conf, pl, on}, exits...)
}
