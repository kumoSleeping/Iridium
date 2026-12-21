# Link 节点更新状态提示与续接设计

本文档整理跨节点 Link 在对端更新重启时的状态提示与断线续接方案，按「第一阶段核心闭环 / 第二阶段后续跟进」分期落地（来源：#1、#4、#7、#11、#14、#23、#26、#31、#33、#39）。

---

## 一、现状与真实缺口（基于 `origin/main`）

Iridium 已有可复用的基础，并非从零开始：

1. **本机更新提示已有**：`internal/server/front.go:192,211` 在新进程就绪前返回 `503 {"code":"starting"}` + `Retry-After: 1`；`web/src/stream.ts:240` 识别后，顶栏 `web/src/link.tsx:25-36`（`LinkDot`）显示灰点 + `top.updating`（「更新中」）而非红点「断开」。
2. **远端 Agent 会话重连窗口已有**：`internal/sessions/remote.go:26,408,472-509` 对已建立的 Link 断连设有 `reconnectGrace = 1m`（覆盖 `SendAs`、`SendIfRunning`、`UploadPart`），`internal/server/far.go:32,83-112` 的 `PrepareLinkRestart` 将截止时间写入 `linkRestartKey`（`"link-restart"`）跨本机重启恢复。
3. **重启探测与去重已有半截**：`internal/link/peer.go:498`（`drivePeer`）已识别 `handoff.Starting(resp)` 并按 1s 重拨；`internal/desktop/side.go:133,183-184` 已识别 `handoff.ErrStarting` 并按 1s 重连；`internal/server/linkviewers.go:63-102` 已有自动重连循环；`internal/channel/channel.go:693-715`（`Say`）已按 `Ref` 去重；`web/src/api/client.ts:558-568` 已携带 `_data.id` 并在 502/503 时重试。

实际使用 Link 节点时的真实缺口：

| 编号 | 现有代码的真实失败 / 卡顿路径 | 代码位置 |
| --- | --- | --- |
| G1 | `drivePeer` 识别 `handoff.Starting` 后未记入节点状态；对端无公网（仅由对端拨入）时本端无法拨出探测 `503 starting`；`api.App` / `api.ServerLink` 只有 `online` / `connected`，无法区分「更新中」与「真断开」。 | `internal/link/peer.go:498`, `internal/api/apps.go:42`, `internal/api/links.go:18` |
| G2 | 公网 `yamux` 心跳为 15s；停机更新前无主动预告、无主动收口，经隧道/代理易出现 15–30s 半开僵尸连接；且非 `handoff.Starting` 窗口（如桌面端重启期间 `connection refused` 或 502）会触发指数退避至 30s。 | `internal/link/peer.go:46,498-503` |
| G3 | `sessions.Remote.offline` 断连时只推 `st.Offline = true`，不携带「更新中」；用户在频道内发给远端 Agent 的消息在 `reconnectGrace` 中静默挂起最多 60s，界面仅见红点「已断开」或无说明的「连接中」。 | `internal/sessions/remote.go:445,472-509`, `web/src/chat/away.tsx:69-70`, `web/src/chat/work.tsx:439,608` |
| G4 | `placeError` 与远端上传转发对断连一律回 `409 offline`；`web/src/chat/upload.ts:91` 见 `status < 500` 直接抛错，导致分块上传撞上对端更新第 1 块即彻底失败（0 次重试）。 | `internal/server/nodes.go:392`, `internal/server/linkuploads.go:113`, `web/src/chat/upload.ts:91` |
| G5 | `web/src/chat/channel/page.tsx:236` 与 `web/src/chat/record.tsx:62` 只挂在本机 WS 的 `opened` 上；对端节点重启恢复时本机 WS 未断，当前打开的远端频道、只读记录和文件浏览器不会自动补拉；冷打开失败后停在空屏。 | `web/src/chat/channel/page.tsx:236`, `web/src/chat/record.tsx:62`, `web/src/filebrowser.tsx` |
| G6 | 桌面端 `internal/desktop/side.go:133,183-184` 已识别 `handoff.ErrStarting`，但未透传给封面 `internal/desktop/rail.go:614`，封面仍只显示「连接中」。 | `internal/desktop/side.go:133,183-184`, `internal/desktop/rail.go:614` |
| G7 | 双边同步更新（`syncupdate.go`）同时重启时，内存中的对端 `updating` 状态会随本机重启丢失，先启动的一侧会把仍在重启的对端误标为「已断开」。 | `internal/server/syncupdate.go`, `internal/server/far.go:83-112` |
| G8 | `message.create` 重复请求（本机与远端皆然）：`_data.id` 全程到达 `Say(Ref)`，但 `Service.Input` 丢掉了 `isNew`，导致 `relay.Post` 命中去重后仍会继续跑 `requestSecrets`、`Names`、`Heard`、`BeforeWake`、`Deliver`（`deliver.go:292` 生成新 UUID 二次唤醒），最坏情况下 `route()` 失败还会调 `Unsay(ch, seq)` 把原消息删掉（详见 3.3.3）。 | `internal/satori/lifecycle.go:274-284`, `internal/relay/post.go:208-247`, `internal/relay/deliver.go:292` |
| G9 | （二期）`ir` CLI / MCP 访问远端节点与 `internal/link/forward.go:34-97` 反向回调（`turnRead` 仅 GET 试 3 次、间隔 250ms+500ms 共 750ms，写请求直接 502）在对端更新时直接报错；CU 首次打开（`cu_relay.go:418-425`）直接返回 `offline` 退出；`linkviewers.go:95-99` 未接 `peerNext()` 最坏等 15s；`terms.go` 未区分更新中断。 | `internal/link/forward.go:34-97`, `internal/server/cu_relay.go:418-425`, `internal/server/linkviewers.go:95-99`, `internal/server/terms.go:811` |

---

## 二、硬性约束（来源：#23、#31、#39、`docs/前端设计规范.md`、`AGENTS.md`）

1. **真断开不被覆盖**：普通断网、关机、崩溃、未发预告且未返回 `503 starting` 的断开，绝不标记 `updating`，照常显示「已断开」。
2. **不新增 UI 组件与显示位置**：侧栏、干活行、位置标、资料卡、管理页、文件浏览器、桌面 Rail 全部复用现有状态位，只改判断条件与文案；`LinkDot` 保持只表示本机 daemon 连接，不塞入远端节点状态；侧栏行用现有灰点，不新造呼吸动画。
3. **文案严格收敛为两句**：复用已有 `top.updating`（「更新中」/ `Updating`），仅新增 `status.connectingUpdate`（「连接中（应用更新）」/ `Connecting (updating)`）；错误码 `node_updating` 直接映射 `top.updating`，不造第三种说法。
4. **单一计时器、单一状态源，不改 `sessions.Remote`**：更新窗口只在 `link.Manager` 持有一份 `updatingUntil[app]`（时长固定复用 `sessions.ReconnectGrace = 1m`），不新增 `ttlMs`、120s 上限、`phase: idle` 撤回，不在 `upload.ts` 另起计时器，也不改 `sessions.Remote` 的等待逻辑。
5. **不另开存储 key**：双边同步更新的跨重启持久化复用 `linkRestartKey`（`internal/server/far.go:32`），旧格式仅做一次回退解码，不加版本号分支。
6. **不造并行入口与冗余字段**：前端只保留 `stream.ts` 现有的 `opened`（扩展可选 `node?: string` 参数），不并存 `onOpened`；自动续发直接调用 `Pending` 现有的 `retry(x)`，不给 `Sent` 新增字段。
7. **新路由按内部 peer 路由登记**：照搬 `linkDirect` 做法，登记进 `access_table_test.go`（六类调用方全部拒绝，仅允许 `gate.PeerApp`），在 `internal/irhelp/api.txt` 用 `! ` 前缀隐藏（不对 agent 暴露，同时满足路由覆盖测试）。

---

## 三、第一阶段：核心闭环（本次实现）

每一项均对应 #1（更新时给提示、别卡住）、#4（更新完续上接入）、#14（核心闭环）与实测缺口 G1–G8。

### 3.1 协议与单一状态源（来源：#1、#4、#31、#39、G1、G2、G7）

1. **在现有 peer 连接上发预告（`POST /v1/internal/link/updating`）**
   - **为什么是 HTTP 路由**：Iridium 的 Link 层没有自定义二进制控制帧，所有节点间控制信令都是在已建立的 `yamux` peer 连接上开一条普通 HTTP 流（与 `POST /v1/internal/link/direct` 同机制：`internal/link/direct.go:798`、`internal/server/linkpeer.go:22-35`）。
   - **只出站拨号 / 只入站接收如何双向都能发**：`internal/link/peer.go:172-174` 的 `peerDial` 对 `<app>.app.invalid` 直接调用 `m.PeerDial(ctx, app)`，在**当前已连着的 `yamux.Session` 上开流**；无论哪一侧发起的 WebSocket（公网或直连）、无论对端有无公网地址或反向 Link 配置，都能直接 `POST http://<app>.app.invalid/v1/internal/link/updating`（无需公网地址，无需反向 TOKEN）。接收端由 `ServePeer`（`internal/server/linkpeer.go:75`）注入 `gate.AsApp(r, app)`，路由通过与 `linkDirect` 共用的 `s.peerApp(r)` 按 `gate.PeerApp(r)` + `isNode(info)` 鉴权，返回 `204 No Content`。
   - **权限表与帮助登记（来源：#39.5）**：
     - `internal/server/access_table_test.go`（与 `linkDirect` 第 109 行同模式）：登记 `"POST internal/link/updating": {}`（仅 peer 连接 `gate.PeerApp` 可调用，其余六类调用方全拒绝）；
     - `internal/irhelp/api.txt`（与 `linkDirect` 第 247 行同模式）：以 `! ` 隐藏前缀登记 `! POST internal/link/updating {} -> 204 ...`（不出现在 agent 的 `ir api help` 中，同时通过路由覆盖检查）。
   - **触发、收口与停机防回连**：
     - Linux daemon 更新的 `restartAsk`（`cmd/iridium/main.go`）直接调用 `s.PrepareLinkRestart()`；本机运行期停止/替换 daemon 的强停路径（`internal/desktop/runtime.go` 的 `beforeKill` / `prepareLocalRestart`）通过本机 unix socket 调用 `POST /v1/internal/update/runtime?prepare=1&pid=<pid>`（`pid` 必填，与非 `prepare` 路径共用同一校验）触发同一 `PrepareLinkRestart()`。桌面端 GUI 的 `relaunch()` 仅重启窗口进程、不动本机 daemon，不触发此钩子。
     - `PrepareLinkRestart` 先置 `s.restarting = true`，再经 `m.NotifyUpdating()` 向所有在线 peer 并发 POST `{}`（单次超时 1.5s，不阻塞重启）并调用 `m.Close()` 关闭现有 peer 连接、停止本端出站重拨（消除 15s 半开僵尸连接，G2）。
     - 在旧进程尚未彻底退出前的优雅关机窗口内，`linkPeerAccept` 见 `s.restarting` 为真一律通过与 `front.go` 共用的 `startingJSON(w)` 返回 `503 {"code":"starting"}` + `Retry-After: 1`，防止对端 `drivePeer` 1s 重拨重新接回旧进程并误清 `updating`。
2. **单一 setter 与单一计时器（来源：#31.1、#31.2、#39.2）**
   - 主动预告（`POST /v1/internal/link/updating`）和被动兜底（`drivePeer` 在 `internal/link/peer.go:498` 收到 `handoff.Starting(resp)`）**共用同一个 setter** `m.MarkUpdating(app)`：
     - 将 `updatingUntil[app]` 设为 `now + sessions.ReconnectGrace`（1 分钟），起/重置该 `app` 的单次到期定时器；
     - 到期未连上则自动清除并触发 `m.changed()`，退回「已断开」；
     - 一旦 `AttachPeer` 重连成功，**立刻清除** `updatingUntil[app]`、停掉定时器并触发 `m.changed()` 与 `peerNext()`。
   - **`sessions.Remote` 保持不动**：它对任意已建立 Link 的断连原本就会等 `reconnectGrace`；`link.Manager` 的 `updating` 状态只用于展示、转发 `503 node_updating` 与 `drivePeer` 1s 快连，不向 `sessions.Remote` 注入额外回调。
   - **快连**：`drivePeer` 在 `m.PeerUpdating(l.App)` 为真期间，遇 `connection refused` / 502 等临时错误保持 `1s` 重试间隔，不指数退避到 30s（G2，覆盖 macOS/Windows 重启窗口）。
3. **跨本机重启持久化（复用 `linkRestartKey`，来源：#31、G7）**
   - `internal/server/far.go:32` 的 `linkRestartKey` 改为写入：
     ```json
     {
       "deadlines": { "n_otae": "2026-12-21T05:00:00Z" },
       "updating":  { "n_otae": "2026-12-21T05:00:00Z" }
     }
     ```
   - `loadFar()` 解码时先按该结构解；若 `deadlines` 和 `updating` 均为空，则做一次回退解码为旧版 `map[string]time.Time`（仅作 `deadlines`），不加版本分支。未过期的 `updating` 经 `m.RestoreUpdating` 恢复进 `link.Manager`。
4. **API 字段、同帧推送与错误码**
   - `api.App`（`internal/api/apps.go`）与 `api.ServerLink`（`internal/api/links.go`）新增字段（并同步 `web/src/api/types.gen.ts`）：
     ```go
     Updating bool `json:"updating,omitempty"`
     ```
     示例：
     ```json
     { "id": "n_otae", "name": "otae", "type": "iridium", "online": false, "updating": true }
     ```
     当 `s.nodeUpdating(app)` 为真时统一输出 `Online: false, Updating: true`（避免旧 `/v1/events` 流尚未收尾时 `Online` 与 `Updating` 竞态）；`publicApps` 同样透传。
   - **同帧节点状态（`api.NodeRows.Nodes`）**：为避免 WebSocket 推送 `noderows` 先于 `GET /v1/internal/apps` 返回（5–20ms 窗口）导致侧栏闪「已断开」或「同步中」，`api.NodeRows`（`internal/api/discover.go`）新增 `Nodes map[string]NodeState \`json:"nodes,omitempty"\``（联合类型 `"online" | "updating" | "offline"`）。`nodeRowsFor`（`internal/server/linkremote.go`）按与 `routes_apps.go` 相同的 `nodeUpdating` / `nodeOnline` 逻辑同帧写入；前端 `fromServerNodeRows` 透传该字段，`slimNodeRows` 持久化到本地快照时将其剥离。
   - 转发错误码：`linknode.go`、`linkremote.go`、`linkuploads.go` 与 `satoriBackend.Fault` 在遇到 `ErrOffline` / `errOffline` 且 `s.nodeUpdating(app)` 为真时，返回：
     - HTTP `503 Service Unavailable`，响应头 `Retry-After: 1`
     - Body：`{"code":"node_updating","message":"<node> is updating"}`（普通离线照常 `409 offline`）。
   - `web/src/toast.tsx:39` 将 `code === "node_updating"` 直接映射为 `t("top.updating")`（「更新中」）。

### 3.2 前端与桌面端状态展示（来源：#1、#7、#23、#31.5、#31.6、G1、G3、G6）

全部复用现有状态位，不新增组件，不改 `LinkDot`：

| 位置 | 现有代码位置 | `!online && updating` | 真断开（`!online && !updating`） |
| --- | --- | --- | --- |
| 侧栏远端组 | `web/src/nodebadge.tsx` `NodeGroupState`、`web/src/sidebar.tsx` | `t("top.updating")`（`更新中`，整组置灰并禁用「+」；重连暖缓存期间保留置灰与禁用「+」并标 `同步中` → 完成后恢复） | 照常 `已断开` |
| 侧栏远端频道行 | `web/src/sidebar.tsx` `SessionRow` | `LINK_COLOR.updating` 灰点（不画离线红点，不新造呼吸动画），Tooltip 标 `更新中` | 照常离线灯 + `已断开` |
| 远端 Agent 位置标 | `web/src/chat/away.tsx` `Where` | 灰点 + `更新中` | 照常红点 `已断开` |
| 远端 Agent 干活行 | `web/src/chat/work.tsx` `ReachLabel` | 合并单一 `ReachLabel({ updating, reached })`；关联节点 `updating` 时在原位显示 `连接中（应用更新）`（覆盖 G3，消除 60s 静默等待感） | 照常 `连接中` / `Where` 标 `已断开` |
| 远端频道空屏加载 | `web/src/chat/channel/page.tsx` | 复用原居中 `<p>` 位：节点 `updating` 且尚无行/消息时显示 `连接中（应用更新）`（不误报 `chat.gone`） | 照常原逻辑 |
| 组/频道资料卡、新建频道组选择、Link 管理页、文件浏览器 | `groupcard.tsx`, `channelcard.tsx`, `newchannel.tsx`, `manage.tsx`, `filebrowser.tsx` | 复用 `nodeIn(id, apps, nodeRows)` 与 `nodeStateText(node)` 显示灰点 `更新中`（`manage.tsx` 直接读 `l.updating`） | 照常 `已断开` |
| 桌面端 Rail 封面 | `internal/desktop/side.go`, `mainwin.go`, `rail.go`, `words.go` | `side.go` 遇 `handoff.ErrStarting` 置 `Starting: true`（`Up: true` 时清除），封面原 `连接中` 改为 `连接中（应用更新）` | 照常 `连接中` / `重试` |

文案仅保留两句：已有 `top.updating`（`更新中` / `Updating`）与新增 `status.connectingUpdate`（`连接中（应用更新）` / `Connecting (updating)`），桌面端 `words.go` 同步补 `连接中（应用更新）`；三态文字统一收口至 `nodeStateText(node)`，灰点颜色统一引用 `LINK_COLOR.updating`。所有读节点在线/更新状态处均把 carried `noderows` 传入 `nodeIn(id, apps, rows)`，且保留 `56c06528` 的 `w.offline` 置灰与禁用「+」保护。

### 3.3 更新完成后的自动续接（来源：#4、#14、#31.3、#31.4、#31.7、#33、#39.1、#39.3、#39.4、G4、G5、G8）

1. **后端快连与预热**：`drivePeer` 1s 重拨 → `AttachPeer` 立刻清 `updating` 并触发 `peerNext()` → Satori 事件流（`internal/link/link.go:577`）与 Sessions 通道（`internal/link/sessions.go:86`）立即重连，`OnChange` 推送 `terminals` 并预热 `noderows`。
2. **前端只保留一个 `opened`（来源：#39.3）**：
   - 保留 `web/src/stream.ts` 现有的 `opened`，扩展签名为 `Set<(node?: string) => void>`，**不新增 `onOpened`**。
   - 本机 WS 就绪（`OP.ready`）时照旧调用 `opened.forEach((f) => f())`（`node === undefined`）；全局唯一一处（`data.ts` 刷新 `apps` 时）检测到某远端节点从 `!online → online` 跳变，调用 `opened.forEach((f) => f(nodeId))`。
   - 现有 5 个仅关心本机的监听方（`upgrade.ts:101`、`data.ts:231`、`face.tsx:46`、`livepreview.ts:74`、`app.tsx:173`）在 `node !== undefined` 时直接返回，原有逻辑不动；`page.tsx`、`record.tsx` 在 `node === undefined || node === targetNode` 时执行补拉，`filebrowser.tsx` 仅在 `node === machine` 时重拉当前目录（频道页补拉 `log.newer(true)`、`members`、远端 `nodeStateSoon` 含干活行和未答 `ask`）。
3. **远端频道发消息自动续发与 `isNew` 幂等修复（来源：#4、#31.7、#33、#39.1、#39.4、G8）**：
   - **`_data.id` → `Say(Ref)` 全链路实测核对**：
     1. `web/src/chat/composer.tsx:557` 生成 UUID `sent.input`，调用 `api.send`；
     2. `web/src/api/client.ts:558` 写入请求体 `_data.id` 发往 `POST /v1/message.create`；
     3. 本地 A `internal/server/linkremote.go:517-542`（`forwardTo`）仅改写 `_data.text` / `_data.seen` / 附件，原样保留 `_data.id`；
     4. `internal/link/client.go:154-169`（`Call`）仅补充 `_data.for`，原样保留 `_data.id`；
     5. 对端 B `internal/satori/satori.go:84`（`SendOpts.ID`）→ `internal/server/satori.go:446-447` → `internal/server/linkremote.go:258`（`linkPost`）将 `ID: o.ID` 传入 `s.relay.Post`；
     6. 对端 B `internal/relay/post.go:191-194,208` 将 `id := p.ID` 传给 `r.out.Input(ch, id, ...)`；
     7. 对端 B `internal/satori/lifecycle.go:274-284` 调用 `s.log.Say(..., Ref: id)` → `internal/channel/channel.go:695-715` 按 `(Channel, Ref)` 去重，已存在时返回旧 `m.Seq` 且 `isNew = false`。
   - **修复 `isNew` 漏洞（本机与远端统一修一处，不分远端专用分支；来源：#39.1）**：
     - `relay.Events.Input` 返回 `(seq int64, isNew bool)`（`internal/satori/lifecycle.go:265-284` 透回 `Say` 的 `isNew`）；
     - 在 `internal/relay/post.go` 紧跟 `Input` 调用之后（以及 `sayCommand`），若 `!isNew`，**在 `requestSecrets`、`Names`、`Heard`、`BeforeWake`、`route()`（避免失败时 `Unsay(ch, seq)` 误删原消息）和 `Deliver` 之前**直接返回 `api.SendReply{Input: id, Seq: seq, Said: true}, nil`。
   - **前端复用现有 `retry(x)`，不新增 `Sent` 字段（来源：#39.4、#46）**：
     - 发送远端消息撞上 `503 node_updating` 时，`composer.tsx` / `retry` 照原有错误处理写入 `x.failed = errText(e)`（由 `toast.tsx` 映射为 `t("top.updating")`，即「更新中」），直接复用 `Pending` 现有气泡显示与手动重试/删除键，**不给 `Sent` 新增任何字段**；
     - 在 `page.tsx` 的 `opened` 回调中，当 `node === farNode(id)` 恢复在线时，对该远端频道 `log.sent` 中所有 `x.failed !== undefined` 的项**直接调用现有 `retry(x)`（`page.tsx:278`）** 完成自动续发（有 `Ref` 去重与 `isNew` 兜底，不会重复写入；别的原因失败的项重发后照常保留失败态），不拿界面文案做判断，也不另写发送路径。
4. **分块上传遇 `503 node_updating` 不消耗失败次数（来源：#31.3、#195、G4）**：
   - `web/src/chat/upload.ts` 抽取 `untilUp(call, signal)` 包装函数覆盖续传探针、创建任务、分块上传与收尾 4 个 API 调用：遇 `e instanceof ApiError && e.status === 503 && e.code === "node_updating"` 时不递增 `fails`，暂停 1000ms（响应 `signal`）后重试（分块路径先经 `api.uploadAt(id)` 对齐断点）；不设前端 60s 计时器——窗口完全由服务端 `updatingUntil` 决定（超时后服务端切回 `409 offline`，上传自然退出报错）。

---

## 四、第二阶段：后续跟进（来源：#11、#13、#14、#26、G9）

以下不放进第一阶段，后续跟进：

1. **CLI / MCP 对端更新透明等待**：`ir api` / `ir sh` / `ir cp` 与 MCP 工具访问 `/@ir/host@<node>/...` 遇 `503 node_updating` 时，参照本机 `Front` unix socket（`internal/server/front.go:25`）短暂等待重连，并在 CLI stderr 输出单行状态。
2. **远端 Agent 反向回调（`internal/link/forward.go:34-97`）**：当前 `turnRead` 仅对 GET 试 3 次（250ms + 500ms 共 750ms），写请求直接 502；二期评估在目标节点 `updating` 时延长读重试及幂等写续接。
3. **Computer Use 首次打开重试与提示**：`internal/server/cu_relay.go:418-425` 在 `first == true` 撞上对端更新时改为等待/提示 `更新中`。
4. **远程终端与 `viewers` 细化**：`internal/server/terms.go:811` 区分因对端更新中断的命令提示；`internal/server/linkviewers.go:95-99` 接入 `peerNext()` 消除最坏 15s 的重订延迟。

---

## 五、第一阶段验证计划

- **Go 测试**：
  - `POST /v1/internal/link/updating` 权限表（`access_table_test.go` 六类调用方拒绝）、仅认 `gate.PeerApp` 对应 Link 节点、经现有 peer `yamux` 连接（含单向出站/入站）触发 `MarkUpdating`、`AttachPeer` 立刻清除、到期自动退回离线；停机窗口内对端立即重拨回 `503 starting` 保持 `updating`。
  - `drivePeer` 遇 `handoff.Starting` 走同一 `MarkUpdating` 且保持 1s 重试；普通断开不设 `updating`（验证真断开不被覆盖）。
  - `PrepareLinkRestart` / `loadFar` 经 `linkRestartKey` 往返恢复未过期 `updating`，且回退兼容旧 `map[string]time.Time`。
  - `linknode` / `linkremote` / `linkuploads` 在节点 `updating` 时回 `503 node_updating` + `Retry-After: 1`，普通离线照常回 `409 offline`；`nodeRowsFor` 同帧输出 `Nodes[app]`（`updating` / `online` / `offline`）。
  - `relay.Post` 携带重复 `ID`（本机与经 `linkPost` 的远端频道）在 `!isNew` 时直接返回原 `Seq`：不重复写库、不跑 `requestSecrets`/`Names`/`Heard`/`BeforeWake`/`Deliver`，且 `route()` 失败场景也不会 `Unsay` 原消息。
  - `internal/desktop` `side.go` 遇 `handoff.ErrStarting` 切封面文案为 `连接中（应用更新）`（`cover_test.go`）。
  - `go test ./...` 与 `go vet ./...`（含 `internal/irhelp/api.txt` 路由覆盖与 `! ` 隐藏测试）。
- **前端测试**（`web/` `npm run check`）：
  - `web/test/linkupdating.test.tsx`：`nodeIn`（含 `noderows.nodes` 优先于陈旧 `apps`）、`NodeGroupState`、`Where`、`WorkLine`、`ChannelPage`、`SessionRow` 对 `updating` 与真断开分别显示「更新中」/「连接中（应用更新）」与「已断开」；`LinkDot` 行为不变。
  - `web/test/linkresume.test.tsx`：扩展后的 `opened(node?)` 在远端节点从 `!online → online` 恢复时驱动频道页补拉、对远端频道里所有 `failed` 的待发消息调用 `retry(x)`、记录页/文件浏览器重拉，且不误触发仅关心本机的监听方；`upload.ts` 的 `untilUp` 遇 `503 node_updating` 不消耗 `fails` 次数并从断点续传，遇 `409 offline` 仍立刻失败。
- **实机双节点验收**：使用真实二进制启动两节点并建立 Link，在 Chromium 下 50ms DOM 轮询验证：更新窗口零「已断开」且零「同步中」闪烁、组「+」禁用、更新期间发消息标「更新中」且恢复后自动续发恰好 1 条、打开着的远端频道自动补拉、真断开照常显示「已断开」。
