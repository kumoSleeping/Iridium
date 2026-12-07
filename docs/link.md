# Link（服务端之间的连接）

一台机器上的 agent 只由那台机器自己的 Iridium 驱动：会话、审批、模型、用量、额度都归它（kumo，2026-12-04）。别的 Iridium 要用它：它的 Iridium（A）以 Satori 应用的身份连**出去**到那个 Iridium（B），agent 在 B 的频道里是成员。一条连接是单向的；配对一次建两条，两边互为对方的应用（见“双向”，kumo，2026-12-05）。实现在 `internal/link`，server 侧的接线和路由在 `internal/server/links.go`。

## 配置（A 上）

- 一条连接：B 的地址、A 的应用在 B 的 TOKEN、提供哪些 agent（`offered`）。存在 A 的状态目录 `links.json`（0600）；TOKEN 不从任何接口给出，也不打印，A 显示的文字里按凭据打码（`[secret:LINK_<ID>]`）。
- 路由：`GET`、`POST /v1/internal/serverlinks`，`POST /v1/internal/serverlinks/{id}/pair`，`DELETE /v1/internal/serverlinks/{id}`。只有主机或非访客的网页登录本人（同公网入口），agent 的 `ir` 和应用都不行。同一份列表也在 `GET /v1/internal/apps` 的 `links` 里（给能建的人），变了走 hub 的 `terminals`。
- `POST {url, offered: [{login, agent, cwd?}], name?, as?, token?}`：`name` 是 B 在这里叫什么（见“名字”）。每项是 A 的应用在 B 的一个登录，背后是 A 的一种 agent（`claude`、`codex`…）；登录的 ID 和名字就是种类，每种一个，给的 `login` 不用（kumo，2026-12-07：以前另起名字的 Fable、角色名、Claude 和 claude 在 B 是同一个 claude 的几份）。0.2.114 起：A 读出以前存下的共享时按种类合并；B 不认另一个 Iridium 不是种类名的登录（422 `bad_login`），升级时删掉以前留下的这类登录，连同它们和已删应用留在频道里的成员；删掉应用或登录时，它们也离开所有频道。只提供 agent 种类，不提供角色（kumo，2026-12-06：角色只是开会话的快捷方式）：`role` 不认，只给它没给 `agent` 的 400；以前存下的角色项读出时去掉。不是某个会话：B 的频道成员要比 A 的任何一个会话活得久。
- 列表里每项带连接是否在线、每个登录在 B 的状态（`ok`、`pending` 等 B 的人批准）、配对的状态。删掉一条：断开、连同 TOKEN 忘掉，B 在这里的应用一起删掉（没有别的连接用它时；它的 TOKEN 作废，B 连回来的那条也断了），名字空出来，再连同一个 B 不会撞上自己留下的应用（kumo，2026-12-06）。

## 建立

- 不抄 TOKEN（kumo，2026-12-04）：`POST` 不带 `token` 就是配对。A 向 B 的 `POST /v1/internal/pair` 申请（名字 `as`，不给时是 A 的公网地址的主机名，没有公网地址用机器名；类型 `iridium`；`logins` 是要提供的登录），B 回配对码；A 的列表里这条 `pairing: "pending"`、`code` 是配对码。B 的人在“请求”里看到同一个码和带来的登录，允许一次：应用建好、这些登录一并批准，A 轮询（2 秒一次）拿到 TOKEN 存下，接着连。
- 配对请求的 `request`（凭它取 TOKEN）只存在 `links.json`，不从接口给出；A 重启后接着问。
- 没成：`pairing` 是 `denied`（B 拒绝）、`expired`（10 分钟没人管）或 `refused`（B 不收，`error` 是原因，如名字不合法）。停在那里，`POST …/{id}/pair` 再申请一次（新的码）。B 连不上、待批太多时自己退避重试，`pairing: "asking"`。
- B 上已有这个名字（同一个 A 再配一次也一样）：B 当即回 409 `name_taken`，不出卡；A 的这条是 `refused`（`refusal: "name_taken"`），列表里写“east 在对方已被占用”；详情里改“在对方的名字”再点重试（`POST …/{id}/pair {as}`），按新名字申请（kumo，2026-12-06）。
- 带 `token` 的照旧：B 上手工建一个应用（管理 → Link → 新建 → Bot），把 TOKEN 给 A；这时每个登录第一次说话（`login.get`）在 B 是新登录，`login_pending`，B 的人各批准一次。
- 界面：A 的管理 → Link → 新建 → Iridium，填地址、名字（可不填）、在对方的名字（`as`，可不填，提示是本服务器自己的名字 `Apps.ownName`）、勾要提供的 agent 种类；这条连接是 Link 组里的一行（配对码、已连接、已拒绝…），B 在 A 上的那个应用不另占一行。

## 双向

配对一次，两边各有一条连到对方的连接（kumo，2026-12-05）。每条都是普通的 Satori 连接，互不依赖。

1. A 的配对请求带 `back`：A 自己的公网地址（`public.origin`；没有就不带，这次只能单向）。
2. B 的人在请求卡片上勾“提供给对方的 Agent”，点允许：`POST internal/needs/{id} {allow, offered}`。不勾就是不提供，只有 A → B 一条。
3. A 取 TOKEN 时（`GET /v1/internal/pair/{request}`）同时拿到 `back`：B 要提供过来的登录。A 把 B 做成自己这里的一个应用（已有的换新 TOKEN）、批准这些登录，再用刚拿到的 TOKEN 调 B 的 `POST /v1/internal/pair/back {token}`，把 B 在 A 这里的 TOKEN 交过去。
4. B 收到后建自己的连接：地址是配对请求里的 `back`，提供的是第 2 步勾的。B 上原来连到这个应用的连接被换掉。
- B 记着“欠 A 一条回连”只在内存里，10 分钟；A 交不过去（B 连不上）下次拨号再交，B 说没有这回事（B 重启过）就算了，剩单向。
- 页面上两边各是 Link 组里的一行，对方在这里的那个应用不另占一行。
- 另一台 Iridium 的登录各按自己的名字叫（`@claude`），不套“应用只有一个登录时按应用名叫”那条（`shownNames`）：否则刚配对完只有一个登录时 `@claude` 叫不到它。

## 共享（文件夹组）

Link 共享的除了 agent 种类，还有文件夹组（kumo，2026-12-06，`docs/node.md`“Link 共享”）。

- 存在共享的一方（A）：`links.json` 里这条 Link 的 `groups`，默认空，什么都不共享。建 Link、允许对方配对（`NeedAnswer.groups`，给回连）时可选；之后在 Link 详情的“共享”里改（`PATCH internal/serverlinks/{id} {groups}`），当即生效。选择器和访客的文件夹组是同一个（只有组，没有单个频道）。
- 由 A 把关：B 经会话连接（`sessions.Path`，A 拨过去的那条）调两个新方法，A 按这条 Link 当下的 `groups` 答（`internal/server/linkshared.go`）：
  - `Shared()` → `api.Shared`：共享的组（ID、名字）和组里没归档的频道（ID、名字、种类、时间；不带目录，不带别的会话 ID）。
  - `ReadShared(频道, before)` → `api.SharedPage`：这个频道（ID，或共享的频道里唯一的开头）的一页消息（人和 agent 说的话，不含事件、提问、在写的），只读，凭据的值打码。频道不在共享的组里：和没有一样，“找不到”。
- 没共享的组 B 看不到，也不知道有：不列，读它的频道和读不存在的频道是同一个错误。A 版本太旧（`hello` 里没有这两个方法）就当没共享。
- B 的页面：`GET internal/shared` 问每个连着的 Iridium（每个至多 5 秒），`GET internal/shared/{节点}/{频道}` 读一页（节点写名字、旧名字或应用 ID）。管理 → Link 里对方那一页（和对方只是应用的那一行）每个共享的组一块，组名做标题，下面是频道；点开是盖住页面的窗口，像转发那样画，只读，顶上“更早的消息”往前翻。列表在页面空闲时、指到 Link 那一行时先取，频道的第一页在行画出来（空闲）、指到、按下时先取。
- 谁能读（B）：主机、非访客的网页登录，和它们回合里的 agent（kumo，2026-12-07：`ir api help shared`），读到的一样；访客、应用、访客回合里的 agent 不能。agent 只读：不在那里说话、不改、不被那里叫起；要说话得 A 的人把 B 的 agent 加进频道。

## 名字

对方在这里叫什么由这边定（kumo，2026-12-05）：

- B 在 A 这里是一个应用，名字就是这个应用的名字。建 Link 时可填（`name`）；不填先是 B 的主机名，配对后用 B 自己的名字（`PairState.name`）。
- A 在 B 那里叫什么由 A 申请时定（`as`），B 的卡上只显示，不改（kumo，2026-12-06）。名字已被占用：B 当即回 409 `name_taken`，不出卡。
- 建 Link 时填的名字按应用名的规则查：不合法、已被别的应用占用，422 `bad_name`（`nameError` 说哪条），什么都不建。只有连到同一地址的那条连接自己的应用不算占用（同地址重建，它改成填的名字）；连接删掉后留下的应用，名字照样算占用，不按名字认回（kumo，2026-12-06）。
- 配对后在 A 上建 B 的应用时名字被占用：不加编号、不认领同名的应用，回连交不过去，这条连接 `taken`、`error` 写明，列表里写“Bee 在此已被占用”；那个应用改名或删掉后下次拨号再建。
- 之后在管理 → Link 的详情页改，就是改这个应用的名字；列表里的名字跟着它。
- 连接不再把自己的名字推给对方（以前连上时 `PUT me/profile {name}`：撞名就 422，成功又会盖掉对方起的名字）。

## 头像

连接把头像带过去、带过来（kumo，2026-12-05）：

- A 自己的头像（设置里那个服务器头像，`server:face`）是 A 的应用在 B 的头像：连上后 `PUT /v1/internal/me/profile`。
- A 提供的 agent 种类没有头像，B 按应用的头像画。
- B 自己的头像是它在 A 这里那个应用的头像：连上时取 `GET /v1/internal/face`；B 换头像时给 Iridium 类型的应用发 `login-updated`，A 再取一次。
- 每样只在变了的时候传（按内容记着上次传的，不落盘：重启后各传一次）。A 这边头像变了（`facesChanged`）立刻再传。

## 还没做

- 界面上改一条连接提供的 agent（现在删了重建）。共享的文件夹组可以改。
- 共享的频道只读消息，不读里面 agent 的会话记录和文件。

## v0.2.98（kumo，2026-12-05）

- 配对一律双向：两边什么都不共享也各建一条连接；同地址重连替换旧连接、认回旧应用。
- 名字不用网址：这台在对方那里叫建 Link 的人的名字，对方在这里叫点允许的人的名字（`PairState.name`）；没有人名（本机窗口、`ir`）时用机器名。
- 界面：管理页 Link 组只放 Iridium，Bot 在 Satori 组；共享哪些 Agent 的那一栏标题是「共享」，每行打勾，默认不勾；请求详情页也有这一栏；频道 + 面板顶上每个连上的 Iridium 一个标签，下面直接是它共享的 Agent。

## 会话接口（kumo 2026-12-05 定，v0.2.108）

别的 Iridium 的 agent 加进频道，和本机的 agent 是同一种成员：频道所在的 Iridium（下称 B）里成员 ID 是 `agent:<会话ID>`，唤醒、消息、上下文拼装都用本机那一套。名字在跑它的 A（kumo，2026-12-06）：A 的状态带 `agentName`（`SessionState`），B 显示，B 不存也不能改（422 `far_nick`）；它的 `PATCH internal/self` 在 A 办，不转给 B。它在 B 的频道里的名字（成员的 `nick`）是 B 的：撞名时 B 给它加 `-2`，B 的人和它自己都能在 B 改（`channels.md`“称呼”）；A 推来的状态里名字变了，B 在各频道重新排名字，成员和资料卡重读。会话本身只在跑它的那台（下称 A）：进程、记录、规则、用量都在 A。B 上没有这个会话的目录，也没有它的进程。

接在 `sessions.Sessions` 这一层（`internal/sessions`）：B 的服务端、频道、页面、Satori 只认这个接口。

- `sessions.Router` 是唯一判断本地还是远端的地方：按会话 ID，记在 B 的 `far:<ID>`（哪个应用、哪个登录）里的交给那个应用的 `Remote`，其余交给本机 `session.Manager`。
- `Remote` 每个方法一行，转成一次调用；A 那边 `sessions.Serve` 按方法名（反射）调自己的 `Sessions`。新加一个方法不用改两边的转发代码。
- 连接：A 在 Link 连上后拨 B 的 `GET /v1/internal/link/sessions`（应用 TOKEN、`X-Iridium-Machine`），一条 WebSocket，每 30 秒 ping 一次。A 先说 `hello`（它答哪些方法、版本）；B 发 `sub`（它在看的会话）；之后 B→A 是调用 `{id, m, a}`，A→B 是回答 `{id, r|e}` 和推送 `{s, notice|state|draft}`。错误按种类（找不到、不在线、拒绝……）在 B 还原成同样的错误。
- A 只答它替 B 跑的会话（`driven:` 记录），别的一律“找不到”。B 能调的是频道里的人对 agent 做的事：读、发、停、答、选模型和思考强度、文件；审批模式、规则、命令行、审批请求是 A 的主人的，B 调不了（`sessions.PeerMay`）。B 发来的话在 A 记作来自 B（下面“用量”），agent 看到的标签仍是 `[link]`。
- 新建：B 加成员时调 `Open{login, model, effort, channel, nick}`，A 按共享的登录新建一个会话（不进侧边栏），给了 `nick` 就在 A 设成它的名字；移出频道调 `Close`。
- B 上的状态：A 推来的状态叠上 B 自己的名字、分组、颜色、所在频道；`Machine` 是那个应用。A 不在线时用最后一次存下的状态（`far-state:<ID>`，10 秒最多存一次），标 `Offline`，调用直接报“不在线”。
- 文件：B 的页面打开这个会话里的文件时经 `File` 从 A 取（最多 32 MB）。
- 文件链接（2026-12-07）：链接由频道所在的 B 给。A 跑的 agent 在 B 叫起的一轮里 `POST internal/links path=<A 上的路径>`：A 先照常建自己的链接（路径不对、读不了当场报错），再把 `{ref: A 的链接 id}` 经 Link 转给 B（同 `TakesIr` 的转发）；B 经 `File` 从 A 取来复制一份，给出 B 的 `ir:<id>`，agent 拿到的是这个，写进 B 的频道就显示。B 的握手要带 `TakesLinks`，旧的 B 不带：仍是 A 的链接，B 上显示不出。不在 B 的一轮里（自己起的）是 A 的链接。B 不替 A 的 agent 读路径（400），`ref` 只认 A 转来的。B 上这个会话的文件 id 是 B 自己的链接时在 B 取，不问 A。
- 额度、用量：B 页面上这个 agent 的额度条经 `Quota`、按住或右键打开的用量经 `Usage`（`GET usage?session=<ID>`）都向 A 要；A 答它替 B 跑的那些会话的用量，不含 A 自己的（kumo，2026-12-06：用量原先总是 B 这台的）。

### 用量（kumo，2026-12-06）

A 替 B 跑的会话花的是 A 的额度，算在 B 名下，不算 A 自己的，也不显示成“已删除”。

- B 每次调用带上这一轮算谁的（`session.Call` 的 `Who`、`Name`：B 上这一轮的来源，和 B 自己的用量一样按 `Owner` 算）。没有人的输入起的调用（脚本、订阅、Iridium 自己告诉 agent 的话）也带：B 按 `Owner` 算这个会话现在算谁的（`farCaller`，挂在 `sessions.Remote.Caller`）。A 把输入记作来自 B（`linkPeer.whose`：B 在 A 是应用就是那个应用，否则 `link:<连接ID>`），登录是 `Who`；名字存在 A 的 `usagename:<B>/<Who>`。
- 头像（kumo，2026-12-06）：调用还带 `Face`，是 `Who` 在 B 的头像地址（B 自己的路径，带 `?v=` 版本；没有头像为空）。A 换了版本才经 Link 取一次（`link.Manager.Image`，后台），存成登录 `<B>/<Who>` 的头像（`login:<B>/<Who>`，同应用登录的头像，`GET apps/{B}/logins/{Who}/avatar`），记下取自哪个地址（`usageface:<B>/<Who>`）；B 说没有了就删掉。
- 用量行：`via` 是 B，`terminal` 是 `<B>/<Who>`。调用没说是谁（只有 0.2.111 之前的 B）：算给这个会话上一次说了是谁的那个调用的人；从来没有说过才只记 B。A 的 `driven:` 记录说这个会话替谁跑，`Owner` 先看它：agent 自己起的一轮同样算给最后一个调用的人。
- 用量页“来源”里 B 和 Bot 一样单独一组（头像 `PeerFace`），下面是 B 上调用它的各人，各用自己在 B 的头像。
- 0.2.111 之前记成 `link` 的行由升级步骤 `0.2.111-usage-link` 改成 B（按会话的 `driven:`；记录已没了且 A 只连着一个 Iridium 时算它的），调用的人当时没记，只算 B。

### 旧会话迁移（v0.2.108 之前的 `link` 种类会话）

- 升级步骤（`internal/upgrade`，加载会话之前，`server.BeforeLoad`）一次做完：种类 `link` 的托管会话记成 `far:<ID>`（标 `Pending`，最后的状态只有种类）；不知道是哪个 Iridium 的（没有 `link:<ID>`）什么都不记。都停掉 holder，目录挪到 `<状态>/released/<ID>`。A 下次连上时 B 调 `Open{resume: ID, only: true}`，A 接着用它原来那个会话。
- 有些旧会话 B 的 ID 和 A 的不一样（A 当年另建的）：A 按 `drives:` 记录把 B 的 ID 对到自己的会话上（`Peer.Alias`），往返的 ID 都换过来。

## 远端工作区（otae-c，2026-12-07；还没做）

B 上可以把 A 那台电脑上的文件夹设成工作区（`docs/workspaces.md`“别的电脑上的工作区”）：频道在 B，agent 由 A 驱动、在那个路径里干活。不列 A 上的会话。为此会话接口要多两样：

- 浏览 A 的文件夹：B 的文件浏览器切到 A 时经 Link 列目录（同 `GET /v1/internal/folders`，A 的选择器规则：家目录里、敏感目录不给）。
- `Open` 带 `cwd`：B 加成员时给频道的路径，A 在那里起会话；不给时用这项提供的 `cwd`（配对时定的，没有就是 A 的临时文件夹）。路径不在 A 的选择器范围里，A 回拒绝。

A 是只接了文件的电脑（没有 Iridium）时不能设工作区。

## 复活（kumo，2026-12-05；`internal/revive`，所有实例升级后整个删掉）

12-04 以前，B 可以把 Agent 放到接入的电脑上跑（执行端）；之后不行了。如果那台电脑上现在跑着一个 Iridium（A），并且 A 和 B 之间有 Link，这些会话就原地改成 A 的：会话 ID、频道成员、名字、头像、频道里的历史都不变。

- A 连 B 时带头 `X-Iridium-Machine`（`machineid.Hash()`）。B 找出当年在机器标识相同的电脑上跑过、种类在这条 Link 的共享里（登录名等于种类，如 `claude`）的会话，记成 `far:<ID>`（`Pending`），本机这份放开（`Manager.Release`），随后 `Open{resume}`（`server/revive.go`）。
- A 只在这个会话的托管目录确实在“替 B 跑过”的执行端目录里（`<join 状态>/<B 的主机>/holds/iridium-hold-<ID>-*`，`revive.RanFor`）时接上本机这个会话，所以 B 不能点名接走 A 的其他会话。接上后它不在 A 的侧边栏里。

### 镜像（v0.2.108 之前，已删）

之前 A 为 B 的每个频道建一个镜像频道，agent 的话经 `satori/applive.go` 实时写回 B。代码已删（v0.2.109）：0.2.108 之前的 Iridium 连过来，带 `_data.writing`、`_data.ask` 的 `message.create` 一律 400，不当成普通消息。B 上已有的这种消息（`_data.far`）照 agent 的话画；A 上的镜像频道留着，是普通频道，`links.json` 不再记哪些是镜像。

### 未做

1. 这种成员没有能到 B 的 `ir`（`HasIR` 为否）：不能自己读频道历史、起标题（名字在 A 改）。
2. `drives:` 别名（`Peer.Alias`）还在：A 的会话 ID 换成 B 的要改 agent 自己的记录（Claude、pi、dsh 的记录按 Iridium 的会话 ID 命名，在 agent 自己的目录里），没做成一次性的升级步骤。
