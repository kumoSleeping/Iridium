# 判权引擎

`docs/access.md` 定的是规则（谁有什么权限）。这里定的是代码怎么走。全部在 `internal/server/may.go`。

## 两条线

1. **进门**：能不能用一台机器（终端、文件、shell、远端桌面），只由 `may` 判。
2. **撤权**：开着不关的操作只由 `admit` 进门。之后名单一变，重判的就是进门那一次 `may`，判不过就停。

## 函数

```go
// holders：c 这次请求带着谁的权限（现在的，不是请求开始时的），以及是否全部撤光。
func (s *Server) holders(c caller) (hs []caller, revoked bool)

// rights：一个持有人在 at 上有什么。只有这里为机器判权调 can 和 linkGrant。
func (s *Server) rights(h caller, at string) (store.Access, *access.Denied)

// may：持有人里有一个满足 need 就过。返回 nil，或第一位持有人的拒绝。
func (s *Server) may(c caller, at string, need access.Need) error

// admit：现在判一次 may 并登记；之后每次 recheckLeases 再判，判不过就调 stop。
// release 在操作自己结束时调。
func (s *Server) admit(c caller, at string, need access.Need, stop func()) (release func(), err error)

// recheckLeases：把 admit 登记过的全部重判一遍。
func (s *Server) recheckLeases()
```

- `at`：`host` 或电脑 ID。
- `need`：`access.NeedBash`（用）、`NeedAdmin`（管）、`NeedUser`（全部群组）。
- 例：`s.may(c, store.Host, access.NeedBash)`。`checkMachine`、`usesWhole` 是它的一行转发。

## 名单从哪来

| 调用者 | 名单 |
|---|---|
| Link 终端里的嵌套 `ir`（`c.linkCommand`） | 远端回合表里 `(App, Agent)` 那一项 |
| Link 来的 Agent（登录是 `agent:<会话>`） | 远端回合表；请求头 `Iridium-Link-Holders` 每次写表。不带这个头就删掉表项，按 `[For]` 判（旧版节点一直如此） |
| 本机回合里的 Agent（`c.session`） | `liveTurnHolders(会话)` |
| 其余（人、Bot、脚本、电脑 TOKEN、本机入口） | `[c]` |

`For`、`originOf` 只记这一轮是谁的（归属、用量、显示），不参与判权。

登记的操作存的是调用者，不存名单，所以名单每次现取。

## 跨节点

- **远端回合表**（`farTurns`）在内存里，键是 `(对面节点, agent:<会话>)`。两处写入：这个 Agent 的每次请求；发起节点推来的 `POST internal/link/holders {agent, holders, seq}`。表项一变就调 `recheckLeases()`。
- **推送**：发起节点记下每个会话把名单发给过哪些节点（`farSent`）。名单变化时推给它们；对面离线或没送到就记为未送达，Link 重连时补推。对面是旧版（404、405）算送达。
- **序号**（`Iridium-Link-Holders-Seq`）：发送方先取序号，再读名单。接收方丢掉序号比表里旧的写入和删除。这样晚到的旧请求不会把撤销盖回去。

### 谁替人说话

Link 送来的请求只带一个名字。说话的节点由 `speaker(h)` 给出（经哪条 Link 来，或哪个节点应用）。

- **主机**：名单按 Link 分开，`linkGrant` 要求这条 Link 上有此人的一行，等于管理者认可过这条 Link 上的这个人。
- **电脑**：属于主人个人，名单只写人，不写节点。所以还要主人认可这个节点的话（`computernodes.go`）：
  1. 名字是说话节点自己的人，或此人在那个节点绑定了账号（`answersFor`）：认。
  2. 主人在那个节点绑定了账号，或在卡片上允许过它（`takesWord`）：认。
  3. 其余：这次拒绝，`Denied.Asks` 带上电脑，主人收到一张 `computer_node` 卡。允许后记在 `computer-node:<主人登录>:<节点>`，对主人名下全部电脑有效，不再问；主人在电脑的名单里移除（`DELETE internal/computers/nodes/{node}`），正在运行的随即停止。
- **凭据**：同样看 `answersFor` 和 Master 在那个节点有没有绑定账号；都没有就按不在名单上处理，每次使用单独审批。

只有此人本来就有权时才走到第 3 条；没有权的照旧直接拒绝，不出卡。列表照常列出电脑（`offers`），真正使用时才出卡。判断只在电脑所在的节点上做，不依赖对面的版本。

对面节点的 hello（`Takes`、`Name`）存在 `link-hello:<Link>`，重启后 Link 恢复之前也知道这一轮该回到哪个节点，不会改用本机身份。

## 什么时候重判

`recheckLeases()` 在这些时候调：名单改动、Link 开关、登录删除（`enforce`）；回合持有人加入、撤销、降权（`refreshTurnHolders`）；远端回合表变化。

自己轮询的操作（`folder.Checked`、`CheckStream`）在回调里直接调 `may`，不登记。

## 规范

1. 用机器的判断只调 `may`，不自己拼名单。
2. 开着不关的东西（终端、socket、远端桌面、Bot 的活）用 `admit` 进门。
3. 对面告诉本机的名单缓存（`receivedGrant`、`mayDirectPeer`、`receivedNodeAdmin`）只用来显示和写提示词，不拦操作；真正的判断在对面。
4. Link 回调（`registerLinkCallback`）是一张"会话加身份"的票，登记时不判权；回来的每次请求按当前持有人现判。

`TestMayScan` 守这几条：

- `may.go` 之外 `s.can(`、`linkGrant(`、`linkRights(`、`liveTurnHolders(`、`.linkHolders` 的出现次数记在测试里，只许减。
- `websocket.Accept(`、`.Hijack()` 所在的函数里必须有 `s.admit(`，例外逐条写明原因。
- `receivedGrant(` 只许出现在列出的文件里。

## 不在引擎里的

- **只认本机名单的判断**（`nonGuest`、`hasAll`、`manager`、`panel`：成员管理、通行密钥、跨频道可见性等）。它们问的是"是不是本机成员"，Link 来的人不算。换成 `may` 会让 Link 的管理员多出权限，所以不换。
- **`revoke.go` 的 `affected()`**：撤权时中断回合、删定时唤醒和脚本。回合的发起者有人、Agent、定时唤醒、脚本、Bot 多种，进门不是同一个判断，重判对不上会在无关的名单改动时打断正在跑的回合。其中用机器的部分按回合当前持有人判。
