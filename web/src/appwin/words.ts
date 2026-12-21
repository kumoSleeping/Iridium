// The app's own pages (ask, who, add, hub) in the app's language (app.json lang; "": system).
// Written in Chinese as key; English here. Kept decoupled from main-app i18n.
import { useSyncExternalStore } from "react";
import { onAnswer } from "./bridge";

const EN: Record<string, string> = {
  "{who} 请求": "{who} asks",
  命令行: "Command line",
  "以后都允许 {who}": "Always allow {who}",
  以后都允许: "Always allow",
  拒绝: "Deny",
  批准: "Approve",
  需要你: "Needs you",
  查看: "View",
  打开频道: "Open channel",
  "还有 {n} 项": "{n} more",
  操作失败: "Action failed",
  允许: "Allow",
  "重启以更新到 {v}": "Restart to update to {v}",
  "下载中 {n}%": "Downloading {n}%",
  更新失败: "Update failed",
  "更新中 {n}%": "Updating {n}%",
  更新中: "Updating",
  "在浏览器中核对代码 {code} 后允许": "Check code {code} in the browser, then allow",
  "在浏览器中选择 {n}": "Pick {n} in the browser",
  在浏览器中允许: "Allow in the browser",
  "无法连接应用": "Can't reach the app",
  添加服务器: "Add server",
  打开本机: "Open this computer",
  连接已有服务器: "Connect server",
  剪切: "Cut",
  复制: "Copy",
  已复制: "Copied",
  粘贴: "Paste",
  全选: "Select all",
  返回: "Back",
  未登录: "Not logged in",
  移除: "Remove",
  确认移除: "Confirm remove",
  服务器地址或邀请链接: "Server address or invite link",
  添加此电脑: "Add this computer",
  连接: "Connect",
  编辑名称: "Edit name",
  关闭: "Close",
  最小化: "Minimize",
  窗口置顶: "Keep on top",
  取消置顶: "Unpin window",
  上一页: "Previous page",
  下一页: "Next page",
  最大化: "Maximize",
  全屏: "Full screen",
  还原: "Restore",
  退出全屏: "Exit full screen",
  收件箱与收藏: "Inbox & Favorites",
  待办: "Inbox",
  收藏: "Favorites",
  全部: "All",
  等你: "Waiting on you",
  "{who} {text}": "{who} {text}",
  标为已完成: "Mark as done",
  完成: "Done",
  已完成: "Done",
  运行中: "Running",
  "{n} 条请求": "{n} requests",
  全部标为已读: "Mark all read",
  标为已读: "Mark as read",
  打开: "Open",
  取消收藏: "Remove from favorites",
  暂无待办: "Nothing needs you",
  暂无收藏: "No favorites yet",
  未命名: "Untitled",
  刚刚: "just now",
  "{n} 分钟前": "{n}m",
  "{n} 小时前": "{n}h",
  "{n} 天前": "{n}d",
  // A session's ask's card (askwords.ts), as the page has them (i18n en.ts).
  运行命令: "Run command",
  改文件: "Edit file",
  读文件: "Read file",
  访问网页: "Fetch from the web",
  用工具: "Use a tool",
  确认计划: "Confirm the plan",
  提问: "Question",
  本会话一直允许: "Always allow in this session",
  照此执行: "Go ahead",
  继续修改: "Keep planning",
  目录: "Folder",
  说明: "Why",
  参数: "Input",
  "理由（可不写）": "Reason (optional)",
  其他回答: "Other answer",
  可多选: "pick any",
  回答: "Answer",
  "{name} 已转交": "Escalated by {name}",
  "{name} 已转交：{reason}": "Escalated by {name}: {reason}",
  // Local Console (#console)
  控制台: "Console",
  浅色: "Light",
  深色: "Dark",
  此刻: "Now",
  "{n}s 前": "{n}s ago",
  内存: "Memory",
  读盘: "Read",
  写盘: "Write",
  读: "R",
  写: "W",
  本机受控进程树总计: "Managed process trees total",
  "监测底座 (iridium run)": "Runtime (iridium run)",
  "Agent 驱动子进程树": "Agent process trees",
  "网页服务 (iridium serve)": "Web server (iridium serve)",
  全部进程: "All processes",
  监测底座: "Runtime",
  休眠: "Sleeping",
  待命: "Standby",
  未启动: "Stopped",
  已停止: "Stopped",
  "托管服务 (预留)": "Managed services (reserved)",
  通用服务托管与定时启动预留槽位: "Reserved for managed services and scheduled tasks",
  终端与文件: "Shell & Files",
  "Agent 驱动": "Agents",
  网页服务: "Web Server",
  关: "Off",
  "{n} 处": "{n} paths",
  "{n} 项": "{n} active",
  公网: "Public",
  已启用: "Enabled",
  已关闭: "Disabled",
  模块开关: "Module",
  允许执行命令: "Allow shell commands",
  开放全部目录: "All folders",
  添加文件夹: "Add folder",
  按需休眠: "On-demand sleep",
  "macOS 权限": "macOS access",
  已授权: "Granted",
  未授权: "Not granted",
  当前状态: "Status",
  按回合唤醒: "Wake per turn",
  活跃回合: "Active turns",
  运行网页服务: "Run web server",
  公网隧道: "Public tunnel",
  接入的服务器: "Connected servers",
  暂无服务器: "No servers",
  已连接: "Connected",
  已断开: "Disconnected",
  仅浏览: "Browse only",
  // Local Console header, server detail & #prefs
  应用偏好: "Preferences",
  本机控制台: "Local Console",
  勿扰: "DND",
  勿扰模式: "Do not disturb",
  检查更新: "Check for updates",
  检查中: "Checking",
  已是最新: "Up to date",
  更新并重启: "Update & restart",
  重启应用: "Restart app",
  确认重启: "Confirm restart",
  "Beta 更新": "Beta updates",
  版本与更新: "Version & updates",
  服务器详情: "Server settings",
  别名: "Alias",
  登录账号: "Signed in as",
  电脑名称: "Computer name",
  提醒方式: "Reminders",
  审批提醒: "Approval requests",
  提及提醒: "Mentions",
  角落弹窗: "Corner popup",
  系统通知: "Notification",
  仅角标: "Badge only",
  静默: "Silent",
  权限与命令: "Permissions",
  开放文件夹: "Shared folders",
  全部文件夹: "All folders",
  开放全部文件夹: "Allow all folders",
  移除服务器: "Remove server",
  外观与窗口栏: "Appearance & rail",
  外观主题: "Theme",
  跟随系统: "System",
  强调色: "Accent color",
  侧栏底色: "Sidebar tint",
  头像框: "Avatar rim",
  黑白: "Monochrome",
  流动: "Flow",
  默认: "Default",
  自定义颜色: "Custom color",
  红: "Red",
  橙: "Orange",
  黄: "Yellow",
  绿: "Green",
  蓝: "Blue",
  紫: "Purple",
  缩放: "Zoom",
  缩小: "Zoom out",
  放大: "Zoom in",
  实际大小: "Reset zoom",
  服务器栏位置: "Server rail",
  左侧: "Left",
  顶部: "Top",
  侧栏图标倾角: "Selected icon tilt",
  左倾: "Left",
  端正: "Straight",
  右倾: "Right",
  风味装饰: "Flavor effects",
  语言: "Language",
  "系统栏、勿扰与更新": "System bar, DND & updates",
  隐藏程序坞图标: "Hide Dock icon",
  显示菜单栏图标: "Menu bar icon",
  菜单栏角标: "Menu bar badge",
  数字: "Number",
  圆点: "Dot",
  辅助功能授权: "Accessibility access",
  快捷键: "Shortcuts",
  全局唤起窗口: "Show window globally",
  上一台服务器: "Previous server",
  下一台服务器: "Next server",
  数字键切服: "Switch by number",
  按下快捷键: "Press keys…",
  未设置: "Not set",
  清除: "Clear",
  快捷键已被占用或无法注册: "Shortcut unavailable or already in use",
  共享成员: "Shared access",
  "前往 {name} 调整": "Manage in {name}",
};

type Lang = "zh" | "en";
const KEY = "ir-app-lang";
const system = (): Lang => (navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en");
const of = (v: string | null): Lang => (v === "zh" || v === "en" ? v : system());

let chosen: string | null = (() => {
  try {
    return localStorage.getItem(KEY);
  } catch {
    return null;
  }
})();
let lang: Lang = of(chosen);
const subs = new Set<() => void>();

/** The app's language as the app says it (its state, a change elsewhere): "zh", "en", "" the system's. */
export function takeAppLang(v: unknown) {
  if (typeof v !== "string") return;
  chosen = v;
  try {
    localStorage.setItem(KEY, v);
  } catch {}
  const l = of(v);
  if (l === lang) return;
  lang = l;
  document.documentElement.lang = l === "zh" ? "zh-CN" : "en";
  subs.forEach((f) => f());
}
onAnswer((d) => "lang" in d && takeAppLang(d.lang));
if (typeof document !== "undefined") document.documentElement.lang = lang === "zh" ? "zh-CN" : "en";

/** The app's language now. */
export const appLang = (): Lang => lang;

/** zh in the app's language; {name}s filled from vars. A word not in the list stays as it is. */
export function w(zh: string, vars?: Record<string, string | number>): string {
  let s = lang === "en" ? (EN[zh] ?? zh) : zh;
  if (vars) for (const [k, v] of Object.entries(vars)) s = s.replaceAll(`{${k}}`, String(v));
  return s;
}

/** Drawn again as the language changes; the language now. */
export function useWords(): Lang {
  return useSyncExternalStore(
    (f) => (subs.add(f), () => void subs.delete(f)),
    () => lang,
  );
}
