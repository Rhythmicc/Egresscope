import { useMemo } from "react";
import { Activity, KeyRound, LogOut, Monitor, Moon, Sun } from "lucide-react";
import { CommandPalette } from "@/components/motion/command-palette";
import { PAGE_SECTIONS, visiblePages } from "../app/page-map";

const PAGE_KEYWORDS = {
  dashboard: ["overview", "home", "status", "stats", "概览", "首页", "流量"],
  connections: ["conn", "active", "history", "session", "连接", "活跃", "历史"],
  audit: ["traffic", "analysis", "ranking", "device", "分析", "排行", "审计"],
  strategies: ["proxy", "node", "group", "select", "delay", "策略", "节点", "分流"],
  rules: ["rule", "domain", "ip", "direct", "reject", "规则"],
  subscriptions: ["sub", "provider", "profile", "订阅", "机场"],
  gateway: ["settings", "runtime", "events", "devices", "geoip", "网关", "设置"],
  users: ["account", "admin", "viewer", "user", "用户", "权限"],
};

const PALETTE_LABELS = {
  placeholder: "搜索页面或快捷操作…",
  empty: "未找到匹配的命令。",
  close: "关闭命令面板",
  dialog: "快捷命令面板",
  list: "命令列表",
  results: "匹配结果",
  navigate: "切换",
  select: "执行",
  dismiss: "关闭",
  recent: "最近使用",
  clearRecent: "清空记录",
};

export function AppCommandPalette({
  open,
  onOpenChange,
  user,
  currentPage,
  onNavigate,
  theme,
  setTheme,
  onCheckHealth,
  onAccount,
  onLogout,
}) {
  const items = useMemo(() => {
    const pages = visiblePages(user).map((item) => ({
      id: `page:${item.id}`,
      label: item.label,
      group: `前往 · ${PAGE_SECTIONS[item.section] || "工作区"}`,
      keywords: [item.id, ...(PAGE_KEYWORDS[item.id] || [])],
      icon: item.icon,
      badge: currentPage === item.id ? (
        <span className="rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary">
          当前
        </span>
      ) : undefined,
      onSelect: () => onNavigate(item.id),
    }));

    const themeItems = [
      { value: "light", label: "切换为浅色主题", icon: Sun, keywords: ["light", "theme", "浅色", "亮色"] },
      { value: "system", label: "主题跟随系统", icon: Monitor, keywords: ["system", "auto", "theme", "系统"] },
      { value: "dark", label: "切换为深色主题", icon: Moon, keywords: ["dark", "theme", "深色", "暗色"] },
    ].map((opt) => ({
      id: `theme:${opt.value}`,
      label: opt.label,
      group: "外观与主题",
      keywords: opt.keywords,
      icon: opt.icon,
      badge: theme === opt.value ? (
        <span className="rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary">
          已启用
        </span>
      ) : undefined,
      onSelect: () => setTheme(opt.value),
    }));

    const actions = [
      {
        id: "action:check-health",
        label: "立即检测网关链路",
        group: "快捷操作",
        keywords: ["health", "check", "ping", "probe", "检测", "健康", "网关"],
        icon: Activity,
        onSelect: () => onCheckHealth?.(),
      },
      {
        id: "action:password",
        label: "修改账户密码",
        group: "快捷操作",
        keywords: ["password", "account", "security", "密码", "账户"],
        icon: KeyRound,
        onSelect: () => onAccount?.(),
      },
      {
        id: "action:logout",
        label: "退出登录",
        group: "快捷操作",
        keywords: ["logout", "signout", "exit", "退出", "注销"],
        icon: LogOut,
        onSelect: () => onLogout?.(),
      },
    ];

    return [...pages, ...themeItems, ...actions];
  }, [user, currentPage, onNavigate, theme, setTheme, onCheckHealth, onAccount, onLogout]);

  return (
    <CommandPalette
      items={items}
      shortcut="k"
      open={open}
      onOpenChange={onOpenChange}
      recent="egresscope-command-recent"
      placeholder={PALETTE_LABELS.placeholder}
      emptyMessage={PALETTE_LABELS.empty}
      labels={PALETTE_LABELS}
    />
  );
}
