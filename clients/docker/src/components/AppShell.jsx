import { useRef, useState } from "react";
import { Desktop, MagnifyingGlass, Moon, Rows, SignOut, Stack, Sun } from "@phosphor-icons/react";
import { visiblePages } from "../app/page-map";
import { GatewayHealthPopover } from "./GatewayHealthPopover";

function StatusPill({ online, health, onCheckHealth, checkingHealth }) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef(null);
  const level = health?.level || (online ? "healthy" : "offline");
  const label = health?.label || (online ? "网关正常" : "网关离线");
  const proxyDelay = health?.checks?.proxy?.ok ? health?.checks?.proxy?.delayMs : null;
  const title = health?.summary ? `${label} · ${health.summary}` : label;

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className={`status-pill is-${level}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        title={title}
        onClick={() => setOpen((current) => !current)}
      >
        <span className="status-dot" />
        <span className="status-copy">{label}</span>
        {proxyDelay != null && <span className="status-metric">{proxyDelay}ms</span>}
      </button>
      {open && (
        <GatewayHealthPopover
          anchor={triggerRef.current}
          health={health}
          online={online}
          checking={checkingHealth}
          onCheck={onCheckHealth}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}

const THEME_OPTIONS = [
  { value: "light", icon: Sun, label: "浅色" },
  { value: "system", icon: Desktop, label: "跟随系统" },
  { value: "dark", icon: Moon, label: "深色" },
];

function ThemeSwitcher({ theme, setTheme }) {
  return (
    <div className="theme-switcher" role="radiogroup" aria-label="主题模式">
      {THEME_OPTIONS.map(({ value, icon: Icon, label }) => {
        const active = theme === value;
        return (
          <button
            key={value}
            type="button"
            role="radio"
            aria-checked={active}
            aria-label={label}
            title={label}
            className={active ? "active" : ""}
            onClick={() => setTheme(value)}
          >
            <Icon weight={active ? "fill" : "regular"} />
          </button>
        );
      })}
    </div>
  );
}

export function Sidebar({
  page,
  setPage,
  collapsed,
  setCollapsed,
  online,
  health,
  onCheckHealth,
  checkingHealth,
  theme,
  setTheme,
  onAccount,
  onLogout,
  onOpenCommand,
  user,
}) {
  return (
    <aside className={`sidebar ${collapsed ? "is-collapsed" : ""}`}>
      <button className="brand" onClick={() => setPage("dashboard")} aria-label="返回状态概览">
        <span className="brand-mark"><Stack weight="fill" /></span>
        <span>Egresscope</span>
      </button>
      {onOpenCommand && (
        <button
          type="button"
          className="sidebar-cmd-btn"
          onClick={onOpenCommand}
          aria-label="打开快捷命令面板 (⌘K)"
          title="快捷搜索 (⌘K)"
        >
          <MagnifyingGlass weight="bold" aria-hidden="true" />
          <span className="sidebar-cmd-label">快捷搜索</span>
          <kbd className="sidebar-cmd-kbd">⌘K</kbd>
        </button>
      )}
      <nav className="nav-list" aria-label="主导航">
        {visiblePages(user).map(item => {
          const Icon = item.icon;
          const active = page === item.id;
          return (
            <button
              key={item.id}
              className={`nav-item ${active ? "active" : ""}`}
              onClick={() => setPage(item.id)}
              title={item.label}
            >
              <Icon weight={active ? "fill" : "regular"} />
              <span>{item.label}</span>
            </button>
          );
        })}
      </nav>
      <div className="sidebar-global">
        <StatusPill online={online} health={health} onCheckHealth={onCheckHealth} checkingHealth={checkingHealth} />
        <ThemeSwitcher theme={theme} setTheme={setTheme} />
        <div className="sidebar-account">
          <button type="button" className="profile-identity" onClick={onAccount} aria-label={`修改 ${user?.username || "demo"} 的密码`} title="修改密码">
            <span className="avatar">{(user?.username || "demo").slice(0, 1).toUpperCase()}</span>
            <span>{user?.username || "demo"}</span>
          </button>
          <div className="sidebar-actions">
            <button className="icon-button" onClick={onLogout} aria-label="退出登录" title="退出登录"><SignOut /></button>
          </div>
        </div>
      </div>
      <button className="collapse-button" aria-label={collapsed ? "展开侧栏" : "收起侧栏"} title={collapsed ? "展开侧栏" : "收起侧栏"} onClick={() => setCollapsed(!collapsed)}>
        <Rows /> <span>收起侧栏</span>
      </button>
    </aside>
  );
}

export function Topbar({ title, online, health, onCheckHealth, checkingHealth, theme, setTheme, onAccount, onLogout, user }) {
  return (
    <header className="topbar">
      <div className="page-title"><h1>{title}</h1></div>
      <div className="topbar-actions">
        <StatusPill online={online} health={health} onCheckHealth={onCheckHealth} checkingHealth={checkingHealth} />
        <span className="last-refresh">刚刚刷新</span>
        <ThemeSwitcher theme={theme} setTheme={setTheme} />
        <button type="button" className="profile-identity" onClick={onAccount} aria-label={`修改 ${user?.username || "demo"} 的密码`} title="修改密码">
          <span className="avatar">{(user?.username || "demo").slice(0, 1).toUpperCase()}</span>
          <span>{user?.username || "demo"}</span>
        </button>
        <button className="icon-button" onClick={onLogout} aria-label="退出登录" title="退出登录"><SignOut /></button>
      </div>
    </header>
  );
}
