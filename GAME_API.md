# MatchCore 房间与会话 API

每个接口使用 `POST /v1/game/{操作}` 和 `Content-Type: application/json`。响应体统一如下，时间单位均为 Unix 毫秒。

```json
{"code":0,"msg":"","data":{},"logid":"3bd019f50ac448ca733af5fd","t":1796047800000}
```

## 服务鉴权

1. 生成 16 个随机字节，编码为 32 位小写十六进制 nonce。以 UTF-8 编码请求体 `{}`，计算实际发送字节的 SHA-256 小写十六进制摘要。
2. 用单个 LF 依次连接方法 `POST`、请求目标 `/v1/game/authorization`、十进制时间戳、nonce、请求体摘要。末尾没有换行。用 UTF-8 的 `SECURITY_SECRET` 计算 HMAC-SHA256，结果编码为小写十六进制。
3. 发送 `X-MatchCore-Timestamp`、`X-MatchCore-Nonce` 和 `X-MatchCore-Signature`。允许两端时钟相差 30 秒，服务端跨实例拒绝重复 nonce。成功返回 `data.token` 与 `data.expiresAt`。
4. 后续业务请求携带 `Authorization: Bearer <token>`。令牌默认有效 3000 ms，过期后用新的 nonce 重新授权。服务令牌、入房预留和玩家的 sessionid 各有独立的用途与生命周期。

## 房间来源

在 `.env` 所在目录下递归读 `games/**/*.yml`。文件名去扩展名即 `game`。默认模式下 `games/bedwars/duo/a.yml` 表示 `proxy=0, group=bedwars/duo, game=a`。在 `GAMES_PATH_TYPE=proxy` 模式，`games/p1/bedwars/duo/a.yml` 得到 `proxy=p1, group=bedwars/duo, game=a`。无分组目录时分组为字符串 `"0"`。YAML 中显式的 `proxy`、`group` 优先，省略或填写 `"*auto*"` 时按路径计算。相同文件名可以出现在不同代理或分组，完整的三元组必须唯一。`describe` 接受一行字符串或字符串列表，列表按换行符拼接。

房间状态为 0 等待、1 进行中、2 关闭、3 离线。等待中的房间可加入，进行中还要求 `allowAfterJoin=true`。在线人数加上未到期的预留必须小于上限才能再分配席位。`minplayer` 供小游戏判断开局。自动上报状态的子服可在 YAML 设置 `requireHeartbeat: true`，让房间在第一条有效上报前保持离线；示例房间使用此设置。

## 列表与匹配

| 操作 | 请求体示例 | 响应 data |
| --- | --- | --- |
| `info` | `{"proxy":["0"],"group":["bedwars"],"game":["a"],"server":["bw-01"]}` | 过滤后的全部房间，可按子服名精确筛选 |
| `available` | `{"group":["bedwars"]}` | 过滤后的可加入房间 |
| `best` | `{"group":["bedwars"]}` | 可加入房间按在线加预留人数降序，人数相同时依次按 proxy、group、game 升序 |
| `join` | `{"player":{"uuid":"00000000-0000-4000-8000-000000000001","name":"Steve"},"group":["bedwars"],"requestid":"4b79a51b-09be-4fd0-8b56-bf51c650d500"}` | 原子分配席位，返回 `{player,room}`，player 含本次新发的 sessionid |

列表过滤字段都可省略。同一数组内任选其一，各字段之间同时满足。分组同时匹配子组。三个列表支持查询参数 `player=true|false`、`t`（默认 10，最大 `GAMES_PAGE_MAX`）、`p`（从 1 开始）、`status`（可省略）。越界页返回最后一页。返回格式为 `{page,games,available,game:[...]}`，两个总数在分页前计算。每个房间返回 `proxy,group,game,name,describe,server,status,online,reserved,minplayer,maxplayer,allowAfterJoin,players`。设置 `player=false` 时 `players` 为 `[]`。

## 入房、离开和统计

成功预留后先安排转服。目标处理插件核对服务器和目标游戏；确认实际进入后调用 `confirm`。预留有效期 30 秒，超时自动释放，预留期间不会增加 `online`。同一次操作的网络重试必须复用 `requestid`，用户新发起的操作应生成新 ID。幂等记录保留 24 小时，期间重试已过期或已退出的预留不会重新抢座。

下面的 `identity` 表示 `{"uuid":"…","name":"Steve"}`，`player` 是服务端返回的完整 `{"uuid":"…","name":"Steve","sessionid":"…"}`。sessionid 是 32 位小写十六进制字符串。每个独立入房会话拥有自己的 ID，查询玩家时保留其全部房间。

| 操作 | 请求体 | 响应 data 与用途 |
| --- | --- | --- |
| `pending` | `{"player":identity,"server":"bw-01"}` | `{sessions:[{player,room}]}`，目标服按玩家及子服找有效预留 |
| `confirm` | `{"player":player}` | `{player,room}`，确认该会话，重复确认不会加人 |
| `player` | `{"player":identity}` | `{sessions:[{player,room}]}`，列出该玩家确认过的全部房间 |
| `leave` | `{"player":player}` | `{removed:true/false}`，释放指定预留或移除指定在线会话 |
| `online` | `{"player":player}` | 返回已确认的 `{player,room}`，便于上报方核对；过期或未知返回 404 |
| `offline` | `{"player":player}` | `{removed:true/false}`，按这次会话处理掉线，迟到的通知只作用于原会话 |
| `status` | `{"proxy":"0","group":"bedwars","game":"a","status":1,"ttlms":30000}` | 更新精确房间状态。上报方在租期内续报，超时房间自动离线，重新上报即可恢复。省略 ttlms 可手工设置持久状态 |
| `stats` | `{}` | `{games,available,players,sessions,reserved}`，players 按 uuid 与 name 去重，sessions 统计已确认的房间成员关系 |

状态上报支持一批 1 到 100 间房，例 `{"rooms":[{"proxy":"0","group":"bedwars","game":"a","status":0}],"ttlms":30000}`。整批校验并原子写入，成功返回 `{"updated":1}`。显式租期范围为 1 到 86400000 毫秒。

同一玩家的游戏房和广播房分别有一个 sessionid。退出游戏房时只传游戏房的 sessionid，广播房保留在线。Monitor 可以用 `player`、`online` 和 `offline` 进行核对及清理。MatchCore 自身不依赖 Monitor 启动，也不扫描子服玩家。

失败返回对应 HTTP 状态、同值的 `code`、可机读的 `msg` 和 `data:null`。常见情况有 400 `bad_request`、401 `unauthorized`、404 `session_not_found`、409 `no_room` / `already_joined` / `request_conflict`、503 `data_unavailable`。网络超时后重试同一加入操作时保留原 requestid。
