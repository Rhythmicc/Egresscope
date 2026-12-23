import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { AnimatedBadge } from "@/components/motion/animated-badge";
import { RefreshButton } from "@/components/motion/refresh-button";

const shanghaiClock = (timestamp) => (
  timestamp
    ? new Intl.DateTimeFormat("zh-CN", {
      timeZone: "Asia/Shanghai",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(new Date(timestamp * 1000))
    : ""
);

function probeTone(ok, delayMs, warnMs = 1000) {
  if (ok === false) return "error";
  if (ok === true) return delayMs != null && delayMs >= warnMs ? "degraded" : "healthy";
  return "pending";
}

export function GatewayHealthPopover({ anchor, health, online, checking, onCheck, onClose }) {
  const popoverRef = useRef(null);
  const [position, setPosition] = useState({ top: 0, left: 0, visibility: "hidden" });

  useLayoutEffect(() => {
    if (!anchor) return undefined;
    const updatePosition = () => {
      const popover = popoverRef.current;
      if (!popover || !anchor.isConnected) return;
      const rect = anchor.getBoundingClientRect();
      const viewport = window.visualViewport;
      const vTop = viewport?.offsetTop || 0;
      const vLeft = viewport?.offsetLeft || 0;
      const vWidth = viewport?.width || window.innerWidth;
      const vHeight = viewport?.height || window.innerHeight;
      const popRect = popover.getBoundingClientRect();
      const width = popRect.width || 276;
      const height = popRect.height || 210;
      const margin = 10;

      let left = rect.left;
      if (left + width > vLeft + vWidth - margin) {
        left = Math.max(vLeft + margin, rect.right - width);
      }
      left = Math.max(vLeft + margin, Math.min(left, vLeft + vWidth - width - margin));

      let top = rect.bottom + 8;
      if (top + height > vTop + vHeight - margin) {
        const above = rect.top - height - 8;
        top = above >= vTop + margin ? above : Math.max(vTop + margin, vTop + vHeight - height - margin);
      }
      setPosition({ top, left, visibility: "visible" });
    };
    updatePosition();
    window.addEventListener("resize", updatePosition);
    window.addEventListener("scroll", updatePosition, true);
    return () => {
      window.removeEventListener("resize", updatePosition);
      window.removeEventListener("scroll", updatePosition, true);
    };
  }, [anchor, health]);

  useEffect(() => {
    const onPointerDown = (event) => {
      if (popoverRef.current?.contains(event.target)) return;
      if (anchor?.contains(event.target)) return;
      onClose?.();
    };
    const onKeyDown = (event) => {
      if (event.key === "Escape") onClose?.();
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [anchor, onClose]);

  const level = health?.level || (online ? "healthy" : "offline");
  const label = health?.label || (online ? "网关正常" : "网关离线");
  const core = health?.checks?.core || { ok: Boolean(online), version: "" };
  const direct = health?.checks?.direct || { ok: null, delayMs: null };
  const proxy = health?.checks?.proxy || { ok: null, delayMs: null, exitNode: null };
  const activeSource = health?.activeSource;

  const coreValue = core.ok ? (core.version || "在线") : "离线";
  const directValue = direct.ok === true
    ? (direct.delayMs != null ? `${direct.delayMs} ms` : "正常")
    : direct.ok === false ? "超时" : "待检测";
  const proxyValue = proxy.ok === true
    ? (proxy.delayMs != null ? `${proxy.delayMs} ms` : "正常")
    : proxy.ok === false ? "超时" : "待检测";

  const sourceValue = activeSource
    ? (activeSource.testedNodes > 0
      ? `${activeSource.aliveNodes}/${activeSource.testedNodes} 可用`
      : `${activeSource.totalNodes} 节点`)
    : null;
  const sourceTone = activeSource && activeSource.testedNodes > 0
    ? (activeSource.aliveNodes === 0 ? "error" : activeSource.aliveNodes / activeSource.testedNodes < 0.7 ? "degraded" : "healthy")
    : "pending";

  const badgeStatus = checking
    ? "loading"
    : level === "healthy"
      ? "success"
      : level === "degraded"
        ? "warning"
        : level === "offline" || level === "error"
          ? "danger"
          : "neutral";

  return createPortal(
    <div
      ref={popoverRef}
      className="gateway-health-popover"
      role="dialog"
      aria-label="网关链路健康详情"
      style={{ top: `${position.top}px`, left: `${position.left}px`, visibility: position.visibility }}
    >
      <div className="ghp-head">
        <AnimatedBadge status={badgeStatus} size="sm" pulse={checking || level === "degraded"}>
          {checking ? "检测中" : label}
        </AnimatedBadge>
        {onCheck && (
          <RefreshButton
            disabled={checking}
            onRefresh={onCheck}
            labels={{ refresh: "立即检测", refreshing: "检测中", updated: "已更新" }}
            className="h-7 rounded-lg px-2.5 text-xs font-medium"
          />
        )}
      </div>
      <div className="ghp-rows">
        <div className="ghp-row">
          <span className={`ghp-dot is-${probeTone(core.ok, null)}`} />
          <span className="ghp-label">内核</span>
          <strong className={`ghp-val is-${probeTone(core.ok, null)}`}>{coreValue}</strong>
        </div>
        <div className="ghp-row">
          <span className={`ghp-dot is-${probeTone(direct.ok, direct.delayMs, 500)}`} />
          <span className="ghp-label">直连</span>
          <strong className={`ghp-val is-${probeTone(direct.ok, direct.delayMs, 500)}`}>{directValue}</strong>
        </div>
        <div className="ghp-row">
          <span className={`ghp-dot is-${probeTone(proxy.ok, proxy.delayMs, 1200)}`} />
          <span className="ghp-label">
            代理出口
            {proxy.exitNode && <small title={proxy.exitNode}>{proxy.exitNode}</small>}
          </span>
          <strong className={`ghp-val is-${probeTone(proxy.ok, proxy.delayMs, 1200)}`}>{proxyValue}</strong>
        </div>
        {activeSource?.name && (
          <div className="ghp-row">
            <span className={`ghp-dot is-${sourceTone}`} />
            <span className="ghp-label">
              节点源
              <small title={activeSource.name}>{activeSource.name}</small>
            </span>
            <strong className={`ghp-val is-${sourceTone}`}>{sourceValue}</strong>
          </div>
        )}
      </div>
      <div className="ghp-foot">
        {health?.checkedAt ? `检测于 ${shanghaiClock(health.checkedAt)}` : health?.probing ? "首次探测中…" : "尚未探测"}
      </div>
    </div>,
    document.body,
  );
}
