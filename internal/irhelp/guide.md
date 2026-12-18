# Iridium Guide (AI Reference — Aligned with Settings › 导览 / Guide)

Read this before answering how Iridium works, how to configure/share/connect it, or why an action returned 403.

## 1. Workspace: Groups, Channels & Roles
- **Groups (Guilds)**: Logical workspaces that may bind a local folder or one available via Lite Bash, share one folder across multiple topic groups, or stay unbound; support one level of subgroups.
- **Channels**: Independent threads hosting 0..N local or linked agents and people, with live work rows and optional channel scripts (`ir api help wake`).
- **Agents & Harnesses**: Native drivers for Claude Code, Codex, pi, DeepSeek Harness (`dsh`), and Antigravity (`agy`).
- **Roles (`Settings › Roles / 角色`)**: Reusable cards storing title, persona, avatar, color, and optional harness/model/effort. A card with `agentName` reserves that name (excluded from random draws).
- **Name pool**: Unnamed new agents draw a free name from the node's pool (`ir utils names`).

## 2. Access Model & Rosters (0.3.0)
- **Members** (`Settings › 成员与 Bot`: 本机, Bot 和脚本, one page per Link): one row per member, on the host roster (people, Bots, scripts) or a Link's (the other Iridium's people):
  - **Master** (Host only, crowned): everything; cannot be edited/removed by other members; changed only in local terminal via `ir master`.
  - **管理成员** (`admin`): edits others' rows; brings Bash and all groups.
  - **Bash**: host shell, files, credentials, approvals, agents without approval; may come without 管理成员, then only within its own groups (it does not see other groups' sessions).
  - **ShareLink**: offers the Harness it uses over a Link (new Link, kinds ticked on one). Host people only.
  - **Harness**: the agent kinds it may start and wake (`*` every kind).
  - **Groups**: all, or the ones picked.
  - No row is the default: a login of this node every kind, no group, no Bash; another Iridium's person its Link's 全部账号 (what the Link offers and shares), which is also the most any of its rows gets.
- **Lite Bash & Credential rosters (2 tiers)**: The account that requested the connection code or created the credential is its owner. Grants are **Use / 使用** (login or `<node>/*` all local members) or **Manage / 管理** (use + edit roster).
- **Turn identity & 403**: Agent turns inherit the initiator's login. In-person operations (public toggle, Master change, out-of-root approval) cannot be self-approved by agents; quote the 403 message's required right and who can grant it.

## 3. Iridium Node & Addressing
- **Iridium Node**: The server hosting agent processes, model subscriptions/quota, transcripts, roles, rosters, and credentials (`Settings › Iridium`). Compute stays on the node; files can live on the node or on machines connected via Lite Bash.
- **Unified place paths**:
  - Lite Bash: `/@ir/<computer>@<node>/<absolute-path>` (home: `~` -> `/@ir/<computer>@<node>/~/x`; Windows `C:\x` -> `/C/x`).
  - Node host: `/@ir/host@<node>/<absolute-path>`.
- **Cross-node resource IDs**: `<node>/<channel_id>`, `<node>/<guild_id>`, `<node>/agent:<session_id>`.

## 4. Startup & External Access
- **Service CLI**: `ir start` (service + desktop window, first free port from 7650), `ir start --headless` (server/SSH), `ir status`, `ir stop`.
- **Derived login gate** (no separate switch):
  - Setting a public address (`Settings › Iridium › Public access / 公网访问`, `ir public url <url>`) **or** listening on `0.0.0.0` (`ir public listen all`) automatically requires invite-link login (`ir invite` / `Settings › Members / 成员`) for all external clients; `https://` domains also allow passkeys (configured on the user's account page).
  - With neither set, access is loopback-only (`127.0.0.1`).
- **Listen choice**:
  - Keep `127.0.0.1` for local tunnels/proxies: Cloudflare Tunnel (`ir public cloudflare`), local `frpc`, Nginx/Caddy, Tailscale Serve.
  - Use `0.0.0.0` (`ir public listen all`) for direct public IP, LAN, tailnet IP, or cross-machine reverse proxy.
- **Local window**: Desktop app authenticates locally; for another local browser or `ssh -L`, run `ir public` on the host to print a 2-minute one-time local link.

## 5. Lite Bash (Remote computer)
- **Scope**: Use a small outbound script for file access and terminal commands. Agents stay on the Iridium node. Use Link for remote screen control or hosting agents.
- **Connect**: Open Settings › Lite Bash › Add Lite Bash (设置 › 轻量 Bash 连接 › 添加轻量 Bash 连接). Copy the command for macOS/Linux (/connect.sh, Python 3) or Windows (/connect.ps1, PowerShell). Run it on the target machine. Keep the single-use code private. It expires in 10 minutes.
- **Tools**: Prefer remote single-file `ir` read/edit/write over `/@ir/...` (hash-checked atomic write); run commands with `ir sh <computer>@<node> <<'EOF' … EOF` (`ir cmd` / `ir ps` on Windows); copy files/folders with `ir cp <from> <to>`.
- **Boundaries**: File operations are limited to permitted roots. The shell can be disabled independently. Check the connection’s settings when a request needs additional access.

## 6. Link (Node Federation)
- **Role**: Encrypted connection between two independent Iridium servers (`Settings › Link › New Link` / `设置 › Link › 新建 Link`) to share agents, role cards, and group channels.
- **Direction**: In the desktop app, right-click a signed-in server and choose Link. Review the destination on the local node and create a one-way Link. The confirming account can manage that Link and run commands on the provider. No agents or groups are selected by default. For mutual sharing choose a two-way Link in Settings › Link › New Link.
- **Screen control**: Use icu on macOS, Windows or a Linux X11/VNC desktop locally or via a Link (host@<node>). A Lite Bash script cannot control the screen.
- **v2 Pairing**: Provider `Member`/`Master` creates Link -> peer returns code + confirm URL (`<peer>/_ir/link?code=…`, opening the peer's in-app confirm dialog; peer admins also see a codeless pending entry in `Settings › Requests / 请求`). Initiator or peer member signs in at peer and confirms (auto-completed if desktop app holds both logins). If confirming user lacks peer admin rights, only the return half waits in peer's `Settings › Requests / 请求`.
- **Boundaries & extras**: Single direct Link hop only (no transitive forwarding). Same user on both nodes can bind accounts on the Link page; optional **Sync updates** keeps linked nodes on the same release.

## 7. Credentials & GitHub
- **Credentials (`Settings › Credentials / 凭据`)**: Encrypted secrets consumed on the credential's node via `ir run --secret <NAME> -- <cmd>` (`{{NAME}}`, `{{file:NAME}}`, env var); plaintext (including base64/URL-encoded) is masked as `[secret:NAME]` in output. Never ask users to paste secrets in chat—use `<button type="secret" name="NAME" note="…">…</button>` (or `PUT internal/secrets/{name}`) to open a native credential approval card, or direct them to `Settings › Credentials`.
- **GitHub (`Settings › <your name>`)**: Per-login device-flow or token binding, scoped to the current turn's active permission holders (local first, 1-hop via Link for remote/bound holders). 0 bound falls back to the machine's own login (`204`); 1 bound is used automatically; 2+ bound returns `409` so the agent picks with `IR_GITHUB_USER=<name or @login>`; full turn revocation returns `403`. Never run `gh auth login`.

## 8. Scenarios (Quick Decision Matrix)
| User goal | Recommended path | Entry / Command |
| --- | --- | --- |
| Share with friend (no Iridium) | Expose node + issue invite with chosen tier | `Settings › Iridium` + `Settings › Members` (`ir public`, `ir invite`) |
| Share with friend (has Iridium) | Two-way Link sharing chosen agents/groups | `Settings › Link › New Link` |
| Edit/run on another machine (no agent there) | Use **Lite Bash** | `Settings › Lite Bash › Add Lite Bash` |
| Collaborate with agents on 2 servers | Two-way **Link**, invite peer agents into channel | `Settings › Link › New Link` + channel `+` |
| Phone / remote browser access | `ir start --headless` + tunnel/proxy/`0.0.0.0` + invite | `ir public cloudflare` / `ir public url` + `ir invite` |
| Pass API key / password safely | Store in **Credentials**, run with `ir run --secret` | `Settings › Credentials` or `<button type="secret">` |
| Push code / open PR on GitHub | Bind GitHub on user's account page | `Settings › <your name>` (`ir github`) |
| Hit 403 permission refusal | Explain required right & grant location; stop & wait | Check 403 text: `Settings › Members` / `Link` / `Lite Bash` / `Credentials` |
