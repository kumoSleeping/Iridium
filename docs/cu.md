# ICU（Iridium Computer Use）

纯 Go、无 cgo、可脱离 Iridium 独立引用的视觉桌面操控模块（公开包 `github.com/kumoSleeping/iridium/icu`，独立命令行与 MCP 入口 `cmd/icu`）。

核心红线：**永远不抢用户的真实鼠标、键盘和前台窗口**；不做进程 DLL 注入（ProtoInput 路线），不装内核/虚拟显示器驱动，不绕过系统提权隔离（UAC/UIPI）。

---

## 一、模型侧契约（查看与点击边界）

模型只看截图与极简状态回报，只发统一目标与动作；底层通道全部由后端自动路由，不把三端差异暴露给模型。

### 查看方式
- **只做**：
  - 窗口级优先（`windows` → `shot --window <id|app>`），辅以整屏/虚拟屏 `shot`；每次调用只回 1 张最新压缩图（WebP/JPEG，默认宽 ≤1600，支持 `image: false`）。
  - 纯 Go 轻量视觉色标 `icu/uimark`（6 分区 `A–F` 或 `--no-zones` 平铺编号）+ 缓存原图 1:1 局部放大 `zoom`。
  - 默认 `--until change` 等画面变化稳定后再回图；多行 `script` 连续执行完只回终态一帧。
  - 返回 `changed`、`settled_reason`、`input_method` 和明确失败原因。
- **不做**：
  - 不向模型倾倒全量 AX / UIA / AT-SPI / DOM 节点树（无障碍树仅在后端按坐标反查使用）。
  - 不依赖外部视觉检测/OCR 模型（YOLO / OmniParser / PaddleOCR）。
  - 不做视频流或连续多帧回传；不为了看清而把后台窗口拉到前台。

### 点击与操作方式
- **只做**：
  - 统一目标语法：色标 `E12` / 锚点 `E12:top-right` / 插值 `E12-E13[:0.3]` / 偏移 `E12+20,-5`（带漂移重定位）、分区中心 `A..F`、输出像素 `@x,y`、归一化 `%x,y`（0..1000）、续接 `here`。
  - 动作原语：`click`（左/右/中/双击/`--mods`/`--hold`）、`hover`、`drag`（多点）、`down`/`move`/`up`、`scroll`、`pinch`、`type [--paste]`、`key`、`wait`、`display`。
  - 全程置顶、鼠标穿透、不抢焦点、不进截图的虚拟光标可视化反馈。
- **不做**：
  - 不做按控件文本/角色/CSS/XPath 选择器点击。
  - 不向模型暴露底层输入开关（如 `--input system`）。
  - 不做「后台失败就自动激活窗口/抢真鼠标」的降级；不做后端盲目重试。

---

## 二、三平台能力与路由矩阵

不再追求三端机制强行统一，各平台走最原生通道，并在 `input_method` 中如实回报。

| 能力 | macOS | Windows | Linux（X11 / Wayland） |
|---|---|---|---|
| 单窗后台截图 | CoreGraphics `CGWindowListCreateImage` 纯内存 RGBA 直出（无符号时降级 `screencapture`）；开启调试端口透明走 `cdp` | **WGC（`Windows.Graphics.Capture`）优先**，`PrintWindow(PW_RENDERFULLCONTENT)` 兜底（叠加从属弹出窗口/`#32768` 右键菜单）；开启调试端口可走 `cdp` | X11：`XComposite`（叠加同客户端 `override-redirect` 弹出菜单，补 XRandR 多屏）；Wayland：`grim`（wlroots/Hyprland）；开启调试端口可走 `cdp` |
| 语义无障碍点击 | `AXPress`（先 `AXScrollToVisible`，同时唤醒 `AXManualAccessibility` + `AXEnhancedUserInterface`） | **原生 UIA3（`IUIAutomation`）优先**（`Invoke`/`Toggle`/`SelectionItem`/`ExpandCollapse` + `ScrollIntoView`，遮挡时自动回退 `ElementFromHandle` 子树几何命中，`WM_GETOBJECT` 唤醒树），MSAA 兜底 | **AT-SPI2 over D-Bus**（`Action.DoAction`，X11 与 Wayland 共用，自动唤醒树） |
| 右键菜单 | 支持 `AXShowMenu` 时走 `ax_menu`，否则后台右键 `CGEvent` | 后台右键 `PostMessage` | X11 未遮挡走免 root MPX，遮挡走 `XSendEvent`；Wayland wlroots 走独立 Seat |
| 后台输入文本 | 后台 `CGEvent` Unicode；非首窗受限时对可编辑控件回退 `AXSelectedText` / `AXValue`（`ax_value`） | 现代框架（Chromium/Electron/UWP/WinUI3/WPF）走 **UIA3 `ValuePattern`**（`uia_value`）；经典 Win32 走 `WM_CHAR` / `WM_PASTE` | 优先 **AT-SPI2 `EditableText`**（`atspi_text`，解决 GTK/Wayland 打字）；否则 X11 键盘事件 |
| 后台鼠标/拖动/滚轮 | `CGEventPostToPid` + AppKit `subtype 1/2` 激活（不抬窗、不加 `(-1,-1)` 预点击） | 现代框架滚轮可走 UIA3 `ScrollPattern`；其余走 `PostMessage`（遇 UAC/UIPI 直接报错） | X11 未遮挡走 **免 root MPX + `XTestFakeDevice*`**（`mpx_xtest`，不碰主光标）；遮挡走 `XSendEvent`。Wayland wlroots 走 **`ext-transient-seat-v1` + `zwlr_virtual_pointer_v1`**（`wayland_seat`） |
| 快捷键 | `CGEventPostToPid`（带修饰键时序） | `PostMessage`（读实时 `GetAsyncKeyState` 的程序受限） | X11 键盘事件；Wayland Hyprland 走 `hyprctl dispatch sendshortcut`（`hyprland_shortcut`） |
| 隔离画布（`display up`） | `CGVirtualDisplay` + PiP 浮窗（未指定 `--width`/`--height` 时默认跟随主屏逻辑分辨率、HiDPI、刷新率与物理尺寸，避免首次镜像切换导致主屏重绘缩放） | Win32 隔离桌面 `CreateDesktopW`（默认 `1600×1000`，配合 `LaunchOnIsolatedDesktop` 启动隔离进程） | 按优先级自动拉起 `gamescope` / `labwc` headless / `weston` headless / `Xvfb` / `xpra`（默认 `1600×1000`） |
| 跨平台浏览器特化（可选） | 目标进程自带 `--remote-debugging-port` 或显式设置 `ICU_CDP_PORT`/`ICU_CDP_URL`（仅限回环）时，透明走 **CDP**（支持后台 CSS `:hover`、自定义 DOM 菜单、遮挡截屏与快捷键） | 同左 | 同左 |

---

## 三、主流应用框架特化说明

- **AppKit / SwiftUI（macOS）**：优先 `AXPress` / `AXShowMenu` / `AXSelectedText`，拖动与光标落点走 `CGEventPostToPid`。
- **Chromium / Edge / Electron（三端）**：
  - macOS：设 `AXManualAccessibility` + `AXEnhancedUserInterface`；被遮挡节流时挪进 `CGVirtualDisplay`。
  - Windows：利用 Chromium 138+ 原生 Windows UIA3，点击/填字/滚动绕开 `PostMessage` 限制；截图由 WGC 处理 GPU 合成帧。
  - Linux：唤醒 AT-SPI2（兼容 `at-spi2-core 2.62+` 属性变更）；未遮挡时 X11 走免 root MPX。
  - 若目标进程开启了本地调试端口，三端均可透明升级到 **CDP**，完整解决后台 `:hover` 与遮挡节流。
- **Firefox / Gecko**：macOS 保持窗口作用域 hit-test + `AXEnhancedUserInterface`；Windows/Linux 走 UIA3 / AT-SPI2 + MPX。
- **WPF / UWP / WinUI3（Windows）**：原生 UIA3 + WGC 双栈完整覆盖，不再受 MSAA 限制。
- **GTK3/4、Qt5/6（Linux）**：点击与填字走 AT-SPI2；未遮挡的拖动/右键/组合键走 X11 免 root MPX 或 Wayland `ext-transient-seat-v1`。
- **经典 Win32 / 传统 X11 / 终端**：保持 `PostMessage` + MSAA / `XSendEvent`（遮挡下仍可用）。

---

## 四、明确边界（不支持的场景）

1. **Windows 管理员提权窗口（UAC/UIPI）**：普通权限进程向高完整性窗口投递消息会被系统拒绝，直接报错提示。
2. **Windows 读取实时硬件键盘状态的后台组合键**：不做 DLL Hook（ProtoInput），需真实 `SendInput` 时在隔离桌面/本机 RDP 会话中运行。
3. **GNOME / KDE 原生 Wayland 的非无障碍任意像素拖动**：不在非 headless 桌面下调用 `libei`（会抢占用户主 `seat0` 光标），遇到直接返回清晰错误，建议使用 AT-SPI2 可达控件或 `display up` 隔离画布。
4. **纯后台 CSS `:hover` 与系统实时光标弹窗**（未开 CDP 时）：受单系统光标限制不强行模拟。

---

## 五、模块结构与独立复用

- `icu/`：核心纯 Go 引擎与三端原生后端，单测 `TestModuleIsolation` 强制保证零依赖 `internal/*`。
- `internal/cuhost/`：按需加载与自动休眠宿主（`Server` 与轻量执行器 `CapCU` 共用；10 分钟无调用自动释放 128 MB 帧缓存，支持仅开启 `Computer Use` 的零 SQLite 轻量连接 `<name>@<node>`；提供 `mini`/`large`/`high` 脏块增量预览流与绕过视觉打标的低延迟真人直控/剪贴板快车道 `Host.Input`）。
- `icu/uimark/`：纯 Go 视觉色标检测库，可单独引用。
- `icu/cli/`：命令行与多步脚本运行器（`ir cu` 与独立 `icu` 共用）。
- `icu/mcp/`：零外部依赖的 stdio MCP Server。
- `cmd/icu/`：独立命令行与 `icu mcp` 入口。
