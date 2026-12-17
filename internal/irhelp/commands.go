package irhelp

// Each admin command's -h / --help (kumo #76): how it is written, what it does step by step, and
// a few examples. In the language of the command's own messages.
var commands = map[string]string{
	"master": `usage: ir master [<login>]
  The Master of this Iridium: Admin[Bash], and no other Admin removes or changes it.
  No login: who it is now. A login (its name or <node>/<login>): that one from now on; only a
  person at this machine's own terminal sets it.
examples:
  ir master              who is Master now
  ir master kumo         kumo is Master
`,
	"public": `用法：ir public [cloudflare [--host <地址>] | url <地址> | off]
  本机的公网地址。开着：地址、方式、状态和一次性本机链接。关着：先问方式，再按步骤开通
  （cloudflared、授权、子域名、隧道、外网检查），每步一行；出错停在那一步，再跑一次接着做。
  开、关、换方式由本机 Master 或 Admin[Bash] 本人在终端里做；这台 Iridium 自己网页里的终端只能看。
例子：
  ir public                                    看状态；关着时按步骤开通
  ir public cloudflare --host ir.example.com   经 Cloudflare 隧道，用这个地址
  ir public url https://ir.example.com         自己的地址（反向代理、Tailscale Funnel 等）
  ir public off                                关闭（不能经公网地址本身）
`,
	"run": `用法：ir run [--secret 名,…] -- 命令 参数…
  带凭据跑一条命令：参数里的 {{名}} 换成值，{{file:名}} 换成存着值的临时文件（命令结束就删）；
  用到的凭据也按名字放进环境变量。输出里的值打码，退出码照命令。
  凭据按它的名单：不在名单上的回合，每次要它的 Master 或 Admin 批。
例子：
  ir run -- git push https://x:{{GITHUB_TOKEN}}@github.com/kumo/foo
  ir run --secret NPM_TOKEN -- npm publish
  ir run -- curl -H "Authorization: Bearer {{API_KEY}}" https://api.example.com
`,
	"github": `usage: ir github [credential get|store|erase | gh …]
  The GitHub logins bound here, * the one this turn uses. What an agent's git and gh run
  through (Iridium puts them in its environment): git's credential helper, and gh as the person
  the turn is for. IR_GITHUB_USER=<member> asks for another's.
examples:
  ir github                    the bound logins, * this turn's
  ir github gh pr list         gh as this turn's person
`,
	"login": `usage: ir login [<address>] [--as <name>] | ir login link <login>
  No address: this terminal as a login of this Iridium (till then ir here speaks as no one);
  --as picks one. An address: this terminal logged in at that Iridium: open the page it prints
  on a device logged in there and pick the number it shows.
  link: a one-time link (10 minutes) that logs one more device in as <login>; it needs the
  public address, and a person at this machine's own terminal (not this Iridium's web terminal).
examples:
  ir login                          this terminal as a login here
  ir login ir.example.com           this terminal at another Iridium
  ir login link kumo                a device link for kumo
`,
	"logout": `usage: ir logout [<address>]
  No address: this terminal as no one here again. An address: its login there ended.
examples:
  ir logout
  ir logout ir.example.com
`,
	"start": `usage: ir start [--headless] [--no-server]
  ir as this computer's service (at login too): the binary placed, the service written and
  started (again), then its window unless --headless. --no-server: no Iridium of its own here,
  only the ones it joins.
examples:
  ir start                 the service and the window
  ir start --headless      the service alone (a server)
`,
	"stop": `usage: ir stop
  The service stopped and taken away; the settings, the binary and the state kept.
examples:
  ir stop
`,
	"status": `usage: ir status
  The version, the service, and what runs here.
examples:
  ir status
`,
	"server": `usage: ir server on|off
  This computer's own Iridium on or off; the service follows at once.
examples:
  ir server off            joins only, no Iridium of its own
  ir server on
`,
	"serve": `usage: ir serve [--no-server]
  What ir start runs, in this terminal, till it closes.
examples:
  ir serve
`,
	"app": `usage: ir app
  Iridium's window (the desktop app); one open already comes forward.
examples:
  ir app
`,
	"computer": `usage: ir computer join <address> [--name <name>] [--roots a,b] [--no-shell] [--proxy] | ls | leave <address>
  join: connect this machine to that Iridium as a Lite Bash connection (files and shell only): it
  prints a code, a person there allows it; --name its name there (default: the host name),
  --roots the folders it gives, --no-shell no command lines, --proxy its updates through that
  Iridium. ls: the Iridiums joined. leave: not joined there any more.
examples:
  ir computer join ir.example.com
  ir computer join ir.example.com --name mac --roots ~/code
  ir computer ls
  ir computer leave ir.example.com
`,
	"icu": `用法：icu（可视化电脑控制，当前版本仅支持 macOS）
  仅支持本机或 Link 节点（host@<node>）内置的原生 cu；不支持轻量 Bash 连接。
  报错时会自动列出当前在线可用的 Link 节点。支持两种模式：
  1. 代理执行模式（icu proxy，适合多步骤常规界面操作）：
     传入 goal（任务目标）+ accept（验收边界）+ stop（紧急停止边界），
     由 Iridium 全局配置的低成本视觉/决策模型自动完成多步点击、输入、滚动并交付最终截图。
     详见：ir help icu proxy
  2. 直接脚本模式：
     传入 script（单条或多行 cu 指令，如 shot / click / type / zoom A..F），手动逐步控制。
  防抢前台：主屏目标窗口被其他窗口遮挡时，scroll/click 会自动拦截并提示；切勿用 osascript activate 强行把应用顶到前台，应改用 display up + display move 虚拟屏隔离操作。
  也可在命令行直接运行 ir cu <子命令> 控制本机。
`,
	"icu proxy": `用法：icu proxy（低成本代理模型多步执行）
  主模型给出任务与边界，点击/输入/滚动循环由 Iridium 服务端调用全局配置的低成本代理模型完成，
  API Key 留在 Iridium 凭据库内，不下发到目标节点；底层走内置原生 /v1/internal/cu/run 内存传图（仅支持本机与 Link 节点，轻量 Bash 连接不支持）。

  调用方式（MCP icu 工具、ir_code 的 ir.cu(host, {...})，或 POST /v1/internal/icu/proxy）：
    computer   选填  目标节点（空为本机，或 host@<node>）
    goal       必填  自然语言任务指令
    accept     必填  验收边界：画面满足即判成功并停止交付
    stop       必填  紧急停止边界：命中（如登录页/验证码/付款/报错）立即熔断并交回控制权
    window     选填  绑定窗口名或窗口 ID（留空则全屏）
    inputs     选填  预设输入槽位 map[string]string（精确文本或 Jev 引擎打字用）
    max_steps  选填  最大步数（默认 12，上限 30）
    engine     选填  临时覆盖引擎："vlm"（默认，qwen/qwen4-35b-a3b）或 "jev"（TypeSafe Jev）

  引擎与默认模型：
    vlm（默认）  OpenRouter / OpenAI 兼容视觉模型，默认 qwen/qwen4-35b-a3b
    jev         TypeSafe Jev 判别式决策模型（OpenRouter typesafe/jev-1.16 或官方 jev-latest）

  凭据与配置（设置页配置或 AI 代配 Secret）：
    - 设置页：设置 › Harness › icu proxy（选引擎、提供商、模型、自定义地址、凭据并测试连接）
    - 自动识别凭据顺序：ICU_PROXY_API_KEY → OPENROUTER_API_KEY → TYPESAFE_API_KEY
    - AI 代配方式：
        1. 用 <button type="secret" name="ICU_PROXY_API_KEY" note="icu proxy API Key"> 或
           ir api PUT internal/secrets/ICU_PROXY_API_KEY note="icu proxy API Key" --wait
           安全存入 Key（不经聊天明文）；
        2. 存完自动生效（默认 OpenRouter + qwen/qwen4-35b-a3b），可在设置页调整引擎/模型/地址。

  接口示例：
    ir api POST internal/icu/proxy computer=host@node window="Google Chrome" \
      goal="在 pkg.go.dev 搜索 golang.org/x/image 并打开 Versions 列表" \
      accept="URL 含 tab=versions 或正文列出 v0.x.x 版本列表" \
      stop="出现登录弹窗、验证码、404 或跳离 pkg.go.dev"
`,
}

// Command is admin command name's help, "" none.
func Command(name string) string { return commands[name] }

// Wants: args (after a command's name) ask for its help: -h or --help before any "--".
func Wants(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}
