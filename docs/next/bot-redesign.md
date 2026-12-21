# Bot 重构方案

> 已按定案实现（2026-12-20，基线 `origin/main` `bf45aa16`，分支 `feat/bot-redesign`）。定案来源：kumo `#8`、`#11`、`#14`、`#17`、`#20`、`#29`、`#36`、`#39`、`#41`、`#46`、`#49`。

## 1. 目标

把 Bot 从“空壳应用 + 独立权限表 + 顶栏按钮”收拢为：**本机节点上归属创建者的 `is_bot` 用户，外部适配器凭 Token 连入即点亮，权限以创建者为上限且默认不带 `admin`/`bash`，按频道显式加入（含 Link 共享频道）。**

本期范围：
- **1 个 Bot 1 个 Token**，允许多个外部适配器连接同时在线；任一连接在线即点亮，全部断开即灰色。
- **不共享 Bot**：不出现在其他 Link 节点的共享列表里。
- **支持跨 Link 访问**：Bot 可被显式加入创建者有权访问的 Link 共享频道，以**独立 Bot 身份**收发消息（不冒用创建者名字/头像）。

## 2. 身份与连接模型

- **归属**：Bot 仅存在于本机节点（`s.self`），不挂在 Lite Bash / 执行电脑下。沿用 `internal/server/appmake.go:94-118`：创建时写入 `info.Owner`（创建者登录 ID），并自带 1 个已批准的默认 `Login`。
- **连接方向**：维持现状（`docs/satori.md:94, 168-182`）。Iridium 作为 Satori 服务端提供 Endpoint 与 Token；外部适配器（Koishi `adapter-satori`、NoneBot 等）连入 `/v1/events` 完成 `IDENTIFY` 后在线。
- **激活态**：后端沿用 `gate` 连接计数（任一活跃连接即 `online: true`，全断开即 `false`）；**前端不显示连接数也不区分外部框架**，只显示两态：
  - 未连接：灰色「未连接」，不计入频道「就绪」人数。
  - 已连接：正常点亮「在线」。
- **`is_bot` 与头像补齐**：修复 `internal/server/satori.go:707-710` 中 `UserOf()` 未给外部 Bot 登录设置 `IsBot: true` 与 `Avatar` 的缺口（agent 和 script 已设置 `IsBot`）。
- **头像单一真源（外部框架 / Link 统一）**：
  - 不按外部机器人框架（Koishi、Entari、NoneBot 等）做分叉，所有接入统一归到 Bot 自身头像：1 Bot 1 Token 下的应用头像（`PUT /v1/internal/apps/{id}/profile`）与默认登录头像同源，改一次同时生效；若启用多登录，单个登录仍走 `GET/PUT/DELETE /v1/internal/apps/{id}/logins/{login}/avatar`（`routes_apps.go:60-65`）。
  - 变更时同步触发两条既有通道：向已连接的 Satori 适配器推 `login-updated`（`appmake.go:327`），向跨 Link 对端更新 `serverlink.Login` 的 `Face` + `FaceVersion`（`linkremote.go:683-687` 改为读取 Bot 自身头像而非创建者的 `gate.AvatarOf(full)`）。
  - 跨 Link 读取复用既有 `nodeFacePath` 代理与 `?v=` 版本缓存（`linknode.go:43`，已白名单包含 `/_ir/avatar/[^/]+`、`/v1/internal/apps/[^/]+/logins/[^/]+/avatar` 与 `/v1/internal/nodes/[^/]+/avatar`）。
  - 编辑权限：仅 Bot 所属节点的创建者/管理员可换头像；跨 Link 对端视角只读展示（带来源节点角标）。
- **无创建者 / 变更联动**：
  - 创建者被撤群组或降权时，Bot 可见上限同步收缩并触发 `enforce` 断开越权订阅。
  - 历史无 `Owner` 或创建者已删除的 Bot 默认无任何群组可见权（标记「无创建者」，需重新指定或删除），不回落为管理员。

## 3. 权限规则

不再维护独立的 Bot `store.Host` 权限行，也不再出现“给了群组权限却不能发言”的割裂状态。

| 能力 | 规则 | 说明 |
| --- | --- | --- |
| 群组可见上限 | 跟随创建者（`owner`） | 本机按 `owner` 的 `all` / `guilds`；远端按 `owner` 的 `receivedGrant` |
| 频道加入 / 收发 | 仅限显式加入的频道 | 写入频道 `people`：`<本机>/<app>/*` 或 `<本机>/<app>/<login>`；`named()` 仍不认 `*` |
| `admin` / `bash` / 终端 / 文件 / 凭据 / 审批 | 默认禁止 | Bot 只作聊天用户收发消息；宿主机能力继续走显式授权（`bot-work` 等） |
| 跨 Link 共享 | 禁止 | 不通过 Link 把本机 Bot 暴露成对端可调用/可添加项 |

要点：
- **可见且可说**收敛为一条判断：`ownerHasGroup(channel) && explicitChannelMember(bot, channel)`。
- `internal/server/channels.go:171-213`（`inChannel`）与 `internal/server/perms.go:320-351`（`enters`、`named`）对 Bot 统一按上面公式校验；`people` 为 `["*"]` 的旧频道默认不包含 Bot。
- `internal/server/actors.go` / `web/src/actors.tsx` 与「设置 › 成员与 Bot」中移除 Bot 独立权限编辑（脚本与定时唤醒保持不变）。

## 4. 跨 Link 访问（独立身份档）

现状 `internal/server/linkaccess.go:306-309`（`seesRemote`）与 `internal/server/linkremote.go:1590-1594`（`remoteLists`）直接拦截了非 `Web/Host` 调用方。改为：

1. **放行条件**：仅对**带有有效 `owner`** 的本机 Bot 放行 `seesRemote`、`remoteLists`、`remoteVisible`，权限上限取 `owner` 在该 Link 上的 `receivedGrant`，且仍限制在 **Bot 被显式加入的远端频道**。
2. **转发身份**（`internal/server/linkremote.go:651-715` `linkLogin`）：
   - 授权代理字段 `For` 携带 `owner` 完整 ID（仅用于对端按 `owner` 判上限，类似 agent 的 `for` 机制）。
   - 发送者身份保留 Bot 自身（`<本机>/<app>/<login>`，带 Bot 名字、Bot 自身 `Face`/`FaceVersion`、`is_bot: true`、`_data.node`），不混用创建者的头像或名字。
3. **事件与撤权**：
   - `remoteVisible`、`cachedGuild` 及 Satori WS 扇出层按 Bot 显式加入的频道精确过滤，不把 Link 上其他频道事件推给外部 Bot。
   - 创建者在远端被撤掉群组、Bot 移出频道或被删除时，立即 `enforce` 停推并拒绝后续请求。
4. **对端与前端适配**：
   - 核对三段式 Bot ID（`<node>/<app>/<login>`）在 `internal/server/linkremote.go`、`internal/server/satori.go` `UserOf` 及 `web/src/who.ts` 中的解析与显示。
   - 核对 `internal/server/access_table_test.go` 路由权限表。

## 5. 前端改动与规范融合

严格对齐 `docs/前端设计规范.md`、`docs/动画.md`、`web/src/motion.css` 与 `web/src/styles.css`。

### 5.1 规范对齐清单（设计 / 动画 / 输入框）

| 规范项 | 现有实现 / Token | 本方案做法 |
| --- | --- | --- |
| 输入框与无搜索框 | `g-field`（`styles.css:1506`）、`manage.tsx:2279` | Bot 列表**不加搜索框**，直接按创建时间从新到旧滚动（避免状态波动导致行跳位）。新建页与改名输入框复用 `g-field`（透明底 + `inset 0 0 0 1px var(--edge)`，聚焦只加深边框为 `var(--ink-4)`），**不放 `×` 清空键**，`autoFocus={fine()}` |
| 弹窗与翻页 | `PopSurface` / `Paged` / `Deeper` / `PageOf` / `Tall`（`create.tsx:27`） | 弹窗开关用 `g-unfold`（`--popup-in: 150ms`、`--popup-out: 100ms`，`@starting-style` + `[data-closed]`，布局框首帧不变）；菜单子页（`Bot` / `全部`）用 `g-page` 整页左右推入（`--move: 220ms`，两页同时可见，不用淡入淡出）配 `Tall`；资料卡 ↔ 编辑资料、设置列表 ↔ 新建页用 `g-slide`（`--slide-x: 20px` / 返回 `-24px`） |
| 折叠与列表动效 | `g-reveal`、`g-fade`、`g-stagger` | `BotFoldCard` 与「已加入频道」展开收起用 `g-reveal`（`0fr ↔ 1fr`，`--expand: 180ms` / `--collapse: 140ms`）；菜单首开 `g-stagger`（`--stagger: 14ms`）；状态切换仅淡变或改色，不重排位置；**禁止给不封顶整列加位移/透明动画**、**不写一次性 `animate()`** |
| 减少动画 | `prefers-reduced-motion` | 位置直接到位，只留淡入淡出 |
| 菜单与状态态 | `MENU_ITEM`、`g-picked`、`g-picked-in`、`g-press` | 悬停、按下、打开弹窗、选中一律用白底细边软阴影（`g-picked`），不铺灰底；同列表等高、长名 `truncate`；不用 `·` 分隔、不用「人」字、不加说明句 |
| 设置页与确认 | `IconKey`、`SureKey`、`AvatarKey`（`Crop`） | 新建用页头右侧 `+` 图标（悬停提示「新建」）；删除用原处一次变红「确认删除」二次点击；换头像直接点头像裁圆上传 |
| 预取与检查 | `useAhead`、`popdata.test.ts`、`movers.test.ts`、`pop.mjs` | Bot 列表、频道 `people`、已加入频道在空闲及 `onPointerEnter`/`onPointerDown`/`onFocus` 预取，弹窗打开即完整；新增动画须在 `movers.test.ts` 登记；弹窗通过 P1/P2/P3 检查 |

### 5.2 顶栏与「就绪」（`web/src/chat/channel/top.tsx`）
- **去掉桌面顶栏独立 Bot 按钮**（原 `top.tsx:257-274`）及**手机「就绪」首行的 `<UsersRound />` 图标**（原 `top.tsx:353-357`）。
- **图标与角标**：全站 Bot 入口统一使用 `<Bot />`（对齐 `web/src/ui.tsx:725` `TYPE_MARKS.bot`）；**16–20px 小头像与顶栏叠放头像不挂角标**（避免白边比头像本身还大、重叠时挡掉一半），`≥28px` 的消息/资料卡/设置头像用**紧凑实底小机器人角标**（占比约 36%、`1px` 细切边，无外圈灰环）。
- **「就绪」叠放头像与计数**（原 `top.tsx:225-240`）：
  - 合并来源：`viewers`（正在看）+ 本频道已加入且 `online` 的 Bot。
  - 排序：**真实用户永远在前**（占满前 3 格后再无 Bot 露头；有空位时由在线 Bot 补位）。
  - 离线灰色 Bot 不计入「就绪」人数。
  - 展开菜单中本频道已加入的 Bot 单独成组「Bot」（不混入「Agent」或「正在看」），**按创建时间从新到旧**排列，**默认最多显示 3 个**；超过 3 个时末尾出现一行 `全部 Bot`（右侧数量 `›`），点开经 `g-page` 推入限高滚动子页（无搜索框）；**≤ 3 个时不显示子页入口**。
  - 顶栏叠放头像封顶 3 格（真实用户优先），Bot 再多也不撑宽顶栏。

### 5.3 `+` 邀请面板（`web/src/chat/channel/invite.tsx`）
- **位置（读法 A，kumo `#46`）**：`Bot` 分组放在节点标签页（`Iridium | <Link 节点>`）的**外部、固定在面板底部**（`Tall` 节点内容之下、分隔线之后）；切换节点标签页时 `Bot` 区块保持原位可见，不再只限于 `Iridium` 标签页。
- **本机频道**：照 `Agent` 那样直接平铺本机 **`Bot`** 分组，**按创建时间从新到旧**排列（已加入打勾、点击即切换，不进入 Agent 草稿确认子菜单）：
  - 本机 Bot **≤ 5 个**：全部直接列出，**不显示**进入专门页面的入口。
  - 本机 Bot **≥ 6 个**：先直接列出最新创建的 **5 个**，末尾出现一行 `全部 Bot`（右侧 `已加入 / 总数 ›`），点开经 `g-page` 推入全部 Bot 子页（限高 `no-bar overflow-y-auto` 滚动，无搜索框，同样按创建时间从新到旧）。
- **Link 共享频道**（`<node>/<channel>`）：维持不共享 Bot 到对端普通频道；但在该远端共享频道里，非访客可照旧管理**宿主节点**的 Bot（`docs/link.md:102, 113`），也可显式勾选加入**本机** Bot（同样按宿主 / 本机清晰分组，合计默认最多显示 5 个，≥ 6 个进 `全部 Bot ›`）。
- 预取：`TopRight` 空闲及指针进入/按下时预取本机 Bot 列表与当前频道 `people`，确保面板打开即完整。

### 5.3 设置 › Bot 与新建页（`web/src/manage.tsx`）
- **新建页**（`NewApp`，`manage.tsx:2244-2289`）：
  - 表单：装饰卡（可选，`Choose` 按文件夹分组；选中即填入其预定名、颜色、头像，创建时复制一次，之后不联动）、头像（`AvatarKey`）、名字、颜色（`ColorDots`）、创建者（只读，显示当前登录）。不接角色卡：设定只对 Iridium 启动的 agent 起作用。
  - 颜色存于 `meta` 的 `app-color:<id>`（随 Bot 删除），`App.color` 返回；`PUT internal/apps/{id}/color` 修改（管理者或创建者）。频道里 Bot 的名字按此颜色标记，同 agent。跨 Link 的 Bot 暂不带颜色。
  - 创建后直接建立 `is_bot: true` 用户（初始灰色「未连接」），跳至其展开卡片并展示一次 Token。
- **列表与详情卡**（`BotFoldCard`，`manage.tsx:1779-1911`）：
  - 收起行：头像（未连接时 `opacity-50 grayscale`）、名字（单行 `truncate`，上限 32 字）、创建者、状态（「在线」或「未连接」）。**按创建时间从新到旧**自然滚动，**不加搜索框**。
  - 展开内容：头像（`AvatarKey`，悬停/点击直接裁圆更换，与新建页和频道资料卡共用同一实现）/改名、创建者、Endpoint 地址、Token（首次显示 / 重新生成）、**已加入频道列表**（点击跳频道，超过 4 个折叠为「还有 N 个」）、删除 Bot（原处确认）。
  - 频道内换头像入口（遵守 `docs/前端设计规范.md`“点头像弹卡”“点头像就是换头像”）：在本机 Bot 的消息头像或「就绪」列表里点开资料卡，创建者/管理员可直接点卡上头像或「编辑资料」换头像（同一套 `AvatarKey`）；跨 Link 对端看到同一张卡，头像只读。
  - 去掉独立权限入口；暂保留现有 `managedLogins` / `runAs` 展示与开关的去留待实施前确认（见第 7 节）。

## 6. 接口与数据结构（最小变更）

优先复用现有 `api.App` 字段（`internal/api/apps.go`），只补充前端展示需要的字段：

```ts
// 现有字段（复用）
interface App {
  id: string;
  name: string;
  avatar?: string;
  owner?: { id: string; name: string };
  online: boolean; // 后端按活跃连接 > 0 计算；界面不展示连接数或外部框架
}

// 示例（按需新增，具体在实施时与后端对齐）
interface BotChannel {
  id: string;
  name: string;
  node?: string; // 空为本机，非空为 Link 节点 ID
}
```

- 频道 `people` 增删继续走 `PUT /v1/internal/channels/{id}/people`，不新增单独协议。
- Satori `UserOf` 对本机外部 Bot 返回 `{ id: "<self>/<app>/<login>", name, avatar, is_bot: true }`。
- 头像上传/删除走现有 `PUT/DELETE /v1/internal/apps/{id}/profile`（与默认登录头像同源）及 `PUT/DELETE /v1/internal/apps/{id}/logins/{login}/avatar`（多登录时），外部适配器亦可用 `PUT /v1/internal/me/logins/{login}/avatar` 自报头像；统一经 `login-updated` 与 Link `Face`/`FaceVersion` + `nodeFacePath` 扩散。
- 跨 Link 转发时 `serverlink.Login` 保留 Bot 身份（`ID` / `Name` / Bot 自身 `Face`）并通过 `For` 携带 `owner` 完整 ID。

## 7. 分步实施与待确认小项

### 实施顺序
1. **后端身份与权限**：`UserOf` 补 `IsBot: true`；`can` / `enters` / `named` / `inChannel` 改为创建者上限 + 频道显式加入（默认无 `admin`/`bash`）；处理无创建者与创建者降权/删除 `enforce`；更新 `TestAccessTable` 与单测。
2. **跨 Link 独立身份**：放开 `seesRemote` / `remoteLists` / `remoteVisible` 对有 `owner` 且显式加入的本机 Bot 的限制；补全 `linkLogin` 独立身份透传、WS 事件按频道过滤、`who.ts` 三段式 Bot ID 展示与跨节点单测。
3. **前端收口与页面完善**：顶栏去 Bot、`<UsersRound />` → `<Bot />`、「就绪」合入在线 Bot（真实用户优先）、`+` 面板 `Iridium` 下新增 Bot 勾选分组、完善新建页与 `BotFoldCard`（连接数与已加入频道）。
4. **文档同步**：更新 `docs/前端设计规范.md`、`docs/channels.md`、`docs/satori.md`、`docs/link.md`、`docs/access.md`。

### 实施前待确认
1. **现有 `bot-work`（`runAs`）与 `managedLogins`**：是否在本次一并隐藏/收口，还是保持现状不动，等 Bot 新模型稳定后再删？
2. **「就绪」菜单里已加入但未连接的 Bot**：默认在「Bot」组末尾画淡标示「未连接」（但不计入顶栏人数），还是只在 `+` 面板里看？
3. **旧的无 `Owner` Bot**：升级后是直接置灰提示「无创建者」，还是迁移时归给本机 Master？

## 8. 验证清单

- 单元测试：
  - 创建 Bot 后未连为 `online: false`、`connections: 0`；两条适配器用同一 Token 连入 `connections: 2`、断一条仍 `online: true`、全断 `online: false`。
  - 未显式加入的频道（含 `people: ["*"]` 旧频道）Bot 不可见、不收事件、不能发言。
  - 创建者有 `admin`/`bash` 时，Bot 仍无终端/文件/凭据/成员管理权限。
  - 创建者被撤群组或删除后，Bot 立即失去对应频道可见权并收到 `enforce`。
  - 跨 Link：Bot 显式加入创建者可见的 B 节点共享频道后，可在 B 收发消息且作者显示为 Bot（非创建者本人）；未加入的共享频道收不到事件。
  - 头像统一：在设置页或本机资料卡修改 Bot（Koishi / Entari 接入均同）头像后，Satori 连接收到 `login-updated`，`UserOf` 返回带新 `?v=` 的 `avatar`，跨 Link 对端显示 Bot 新头像而非创建者头像且不需刷新缓存。
- 前端检查：`cd web && npm run check`；后端检查：`go vet ./... && go test ./...`。
- 界面手检（桌面与 `PHONE` 竖屏）：顶栏无独立 Bot 键；「就绪」真实用户优先、离线 Bot 不计入；`+` 面板里 `Bot` 固定在底部（切节点页仍可见），`≤ 5` 个不出现 `全部 Bot ›`、`≥ 6` 个推入 `g-page` 滚动子页；Link 共享频道可同时管理宿主节点与本机 Bot；无搜索框、打开即完整无抖动。
