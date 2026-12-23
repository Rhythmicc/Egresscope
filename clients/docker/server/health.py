from __future__ import annotations

import asyncio
import copy
import logging
import re
import statistics
import threading
import time
from collections.abc import Callable
from typing import Any

import httpx

logger = logging.getLogger("egresscope.health")

DIRECT_PROBE_URLS: tuple[str, ...] = (
    "http://connect.rom.miui.com/generate_204",
    "http://connectivitycheck.platform.hicloud.com/generate_204",
)
PROXY_PROBE_URLS: tuple[str, ...] = (
    "https://www.gstatic.com/generate_204",
    "https://cp.cloudflare.com/generate_204",
)
NODE_PROBE_URL = "https://www.gstatic.com/generate_204"
DIRECT_TIMEOUT_MS = 3000
PROXY_TIMEOUT_MS = 5000
NODE_TIMEOUT_MS = 4000
NODE_PROBE_CONCURRENCY = 8
MANUAL_GATEWAY_COOLDOWN_SECONDS = 5

_LEADING_DECORATION_RE = re.compile(
    r"^[\s\U0001F1E6-\U0001F1FF\U0001F300-\U0001FAFF\u2600-\u27BF\uFE0F\u200D]+"
)


def _strip_leading_emoji(name: str) -> str:
    return _LEADING_DECORATION_RE.sub("", str(name or "")).strip()


def resolve_entry_chain(proxies: dict[str, Any]) -> tuple[str | None, str | None, list[str]]:
    """Locate the active entry Selector group and walk its `now` chain to the leaf exit."""
    if not isinstance(proxies, dict) or not proxies:
        return None, None, []

    entry_group: str | None = None
    for candidate in ("🚀 节点选择", "节点选择"):
        item = proxies.get(candidate)
        if isinstance(item, dict) and isinstance(item.get("all"), list):
            entry_group = candidate
            break

    if entry_group is None:
        for name, item in proxies.items():
            if not isinstance(item, dict) or item.get("type") != "Selector":
                continue
            if _strip_leading_emoji(str(name)) == "节点选择":
                entry_group = str(name)
                break

    if entry_group is None:
        for name, item in proxies.items():
            if not isinstance(item, dict) or item.get("type") != "Selector":
                continue
            if str(name) != "GLOBAL":
                entry_group = str(name)
                break

    if entry_group is None and isinstance(proxies.get("GLOBAL"), dict):
        entry_group = "GLOBAL"

    if entry_group is None:
        return None, None, []

    chain: list[str] = [entry_group]
    visited: set[str] = {entry_group}
    current = entry_group
    for _ in range(8):
        item = proxies.get(current)
        if not isinstance(item, dict):
            break
        nxt = item.get("now")
        if not isinstance(nxt, str) or not nxt or nxt in visited:
            break
        chain.append(nxt)
        visited.add(nxt)
        current = nxt
        if not isinstance(proxies.get(current), dict) or not isinstance(proxies[current].get("all"), list):
            break

    exit_node = chain[-1] if len(chain) > 1 else entry_group
    return entry_group, exit_node, chain


def evaluate_subscription_health(
    item: dict[str, Any],
    live_probe: dict[str, Any] | None,
    *,
    active_in_gateway: bool,
    now: float | None = None,
) -> dict[str, Any]:
    """Compute a deterministic multi-signal health verdict for a subscription."""
    current_time = float(time.time() if now is None else now)
    last_error = str(item.get("lastError") or "").strip()
    fetched_at = item.get("fetchedAt")
    node_count = int(item.get("nodeCount") or 0)
    usage = item.get("usage") if isinstance(item.get("usage"), dict) else {}

    alive_nodes: int | None = None
    tested_nodes = 0
    total_nodes = node_count
    availability: float | None = None
    median_delay_ms: int | None = None
    best_delay_ms: int | None = None
    checked_at: int | None = None

    if active_in_gateway and isinstance(live_probe, dict):
        tested_nodes = int(live_probe.get("testedNodes") or 0)
        if live_probe.get("totalNodes") is not None:
            total_nodes = int(live_probe.get("totalNodes") or node_count)
        checked_at = int(live_probe["checkedAt"]) if live_probe.get("checkedAt") else None
        if tested_nodes > 0:
            alive_nodes = int(live_probe.get("aliveNodes") or 0)
            availability = round(alive_nodes / tested_nodes, 3)
            median_delay_ms = (
                int(live_probe["medianDelayMs"])
                if live_probe.get("medianDelayMs") is not None
                else None
            )
            best_delay_ms = (
                int(live_probe["bestDelayMs"])
                if live_probe.get("bestDelayMs") is not None
                else None
            )

    if not fetched_at and not last_error:
        return {
            "level": "pending",
            "label": "待拉取",
            "reason": "尚未拉取节点",
            "activeInGateway": active_in_gateway,
            "aliveNodes": None,
            "testedNodes": 0,
            "totalNodes": total_nodes,
            "availability": None,
            "medianDelayMs": None,
            "bestDelayMs": None,
            "checkedAt": checked_at,
            "issues": [],
        }

    hard_errors: list[tuple[str, str]] = []  # (label, issue_text)
    degraded: list[tuple[str, str]] = []     # (label, issue_text)

    if last_error:
        hard_errors.append(("刷新失败", "刷新失败"))

    if active_in_gateway and tested_nodes > 0 and alive_nodes == 0:
        hard_errors.append(("节点全失", f"0/{tested_nodes} 节点可用"))

    try:
        expire = float(usage.get("expire") or 0)
    except (TypeError, ValueError):
        expire = 0.0
    if expire > 0:
        remaining = expire - current_time
        if remaining <= 0:
            hard_errors.append(("已过期", "订阅已过期"))
        elif remaining <= 7 * 86400:
            days = max(1, int(remaining // 86400))
            degraded.append(("即将到期", f"{days} 天后到期"))

    try:
        quota_total = float(usage.get("total") or 0)
        quota_used = float(usage.get("upload") or 0) + float(usage.get("download") or 0)
    except (TypeError, ValueError):
        quota_total = 0.0
        quota_used = 0.0
    if quota_total > 0:
        pct = quota_used / quota_total
        if pct >= 0.98:
            hard_errors.append(("流量耗尽", f"流量 {min(100, round(pct * 100))}%"))
        elif pct >= 0.85:
            degraded.append(("流量紧张", f"流量 {round(pct * 100)}%"))

    if fetched_at and node_count == 0 and not last_error:
        hard_errors.append(("无可用节点", "无可用节点"))

    if active_in_gateway and tested_nodes > 0 and alive_nodes is not None and alive_nodes > 0:
        if (alive_nodes / tested_nodes) < 0.7:
            degraded.insert(0, ("部分可用", f"{alive_nodes}/{tested_nodes} 节点可用"))
        if median_delay_ms is not None and median_delay_ms >= 1000:
            degraded.append(("延迟偏高", f"中位延迟 {median_delay_ms} ms"))

    issues = [issue for _, issue in hard_errors] + [issue for _, issue in degraded]

    if hard_errors:
        level = "error"
        label = hard_errors[0][0]
    elif degraded:
        level = "degraded"
        label = degraded[0][0]
    else:
        level = "healthy"
        label = "健康" if active_in_gateway else "备用就绪"

    if active_in_gateway and tested_nodes > 0 and alive_nodes is not None:
        if alive_nodes == 0:
            reason = f"0/{tested_nodes} 可用"
        elif median_delay_ms is not None:
            reason = f"{alive_nodes}/{tested_nodes} 可用 · {median_delay_ms} ms"
        else:
            reason = f"{alive_nodes}/{tested_nodes} 可用"
    elif issues:
        reason = " · ".join(issues[:2])
    elif active_in_gateway:
        reason = f"{node_count} 节点 · 待测活"
    else:
        reason = f"{node_count} 节点 · 备用"

    return {
        "level": level,
        "label": label,
        "reason": reason,
        "activeInGateway": active_in_gateway,
        "aliveNodes": alive_nodes,
        "testedNodes": tested_nodes,
        "totalNodes": total_nodes,
        "availability": availability,
        "medianDelayMs": median_delay_ms,
        "bestDelayMs": best_delay_ms,
        "checkedAt": checked_at,
        "issues": issues,
    }


def evaluate_combo_health(
    combo: dict[str, Any],
    sub_probes: dict[str, dict[str, Any]],
    *,
    active_in_gateway: bool,
) -> dict[str, Any]:
    """Aggregate member subscription probes into a health verdict for a rotation combo."""
    last_error = str(combo.get("lastError") or "").strip()
    pool = combo.get("pool") if isinstance(combo.get("pool"), dict) else {}
    total_nodes = int(pool.get("nodeCount") or 0)
    sub_ids = [str(sid) for sid in (combo.get("subscriptionIds") or [])]

    tested_nodes = 0
    alive_nodes = 0
    delays: list[int] = []
    checked_at: int | None = None

    if active_in_gateway and sub_probes:
        for sid in sub_ids:
            probe = sub_probes.get(sid)
            if not isinstance(probe, dict):
                continue
            tested_nodes += int(probe.get("testedNodes") or 0)
            alive_nodes += int(probe.get("aliveNodes") or 0)
            for value in probe.get("delays") or []:
                if isinstance(value, (int, float)) and value > 0:
                    delays.append(int(value))
            probe_ts = probe.get("checkedAt")
            if isinstance(probe_ts, (int, float)):
                checked_at = max(checked_at or 0, int(probe_ts))

    availability = round(alive_nodes / tested_nodes, 3) if tested_nodes > 0 else None
    median_delay_ms = int(round(statistics.median(delays))) if delays else None
    best_delay_ms = min(delays) if delays else None

    hard_errors: list[tuple[str, str]] = []
    degraded: list[tuple[str, str]] = []

    if last_error:
        hard_errors.append(("刷新失败", "组合同步失败"))
    if total_nodes == 0:
        hard_errors.append(("无可用节点", "节点池为空"))
    if active_in_gateway and tested_nodes > 0:
        if alive_nodes == 0:
            hard_errors.append(("节点全失", f"0/{tested_nodes} 节点可用"))
        elif (alive_nodes / tested_nodes) < 0.7:
            degraded.append(("部分可用", f"{alive_nodes}/{tested_nodes} 节点可用"))
        if median_delay_ms is not None and median_delay_ms >= 1000:
            degraded.append(("延迟偏高", f"中位延迟 {median_delay_ms} ms"))

    issues = [issue for _, issue in hard_errors] + [issue for _, issue in degraded]
    if hard_errors:
        level, label = "error", hard_errors[0][0]
    elif degraded:
        level, label = "degraded", degraded[0][0]
    else:
        level = "healthy"
        label = "健康" if active_in_gateway else "备用就绪"

    if active_in_gateway and tested_nodes > 0:
        if alive_nodes == 0:
            reason = f"0/{tested_nodes} 可用"
        elif median_delay_ms is not None:
            reason = f"{alive_nodes}/{tested_nodes} 可用 · {median_delay_ms} ms"
        else:
            reason = f"{alive_nodes}/{tested_nodes} 可用"
    elif issues:
        reason = " · ".join(issues[:2])
    elif active_in_gateway:
        reason = f"{total_nodes} 节点 · 待测活"
    else:
        reason = f"{total_nodes} 节点 · 备用"

    return {
        "level": level,
        "label": label,
        "reason": reason,
        "activeInGateway": active_in_gateway,
        "aliveNodes": alive_nodes if tested_nodes > 0 else None,
        "testedNodes": tested_nodes,
        "totalNodes": total_nodes,
        "availability": availability,
        "medianDelayMs": median_delay_ms,
        "bestDelayMs": best_delay_ms,
        "checkedAt": checked_at,
        "issues": issues,
    }


def aggregate_gateway_health(
    *,
    core_ok: bool,
    core_version: str,
    direct: dict[str, Any],
    proxy: dict[str, Any],
    db_ok: bool,
    active_source: dict[str, Any] | None,
    checked_at: int | None,
    probing: bool,
) -> dict[str, Any]:
    """Combine core, direct, proxy, database, and active-source checks into a 3-tier verdict."""
    direct_ok = direct.get("ok")
    proxy_ok = proxy.get("ok")
    direct_ms = direct.get("delayMs")
    proxy_ms = proxy.get("delayMs")

    if not core_ok:
        level = "offline"
        label = "网关离线"
        summary = "核心控制器无响应"
    elif checked_at is None:
        level = "healthy"
        label = "网关正常"
        summary = "正在探测链路"
    elif direct_ok is False and proxy_ok is False:
        level = "offline"
        label = "网络中断"
        summary = "直连与代理均不可达"
    elif proxy_ok is False:
        level = "degraded"
        label = "出口异常"
        summary = (
            f"直连 {direct_ms} ms · 代理出口超时"
            if direct_ok and direct_ms is not None
            else "代理出口超时"
        )
    elif direct_ok is False:
        level = "degraded"
        label = "直连异常"
        summary = "代理可用 · 直连探针超时"
    elif not db_ok:
        level = "degraded"
        label = "存储异常"
        summary = "运行数据库不可用"
    elif proxy_ms is not None and proxy_ms >= 1200:
        level = "degraded"
        label = "延迟偏高"
        summary = f"代理出口 {proxy_ms} ms"
    elif (
        isinstance(active_source, dict)
        and int(active_source.get("testedNodes") or 0) > 0
        and int(active_source.get("aliveNodes") or 0) == 0
    ):
        level = "degraded"
        label = "节点异常"
        summary = f"{active_source.get('name') or '当前节点源'} 节点全部超时"
    else:
        level = "healthy"
        label = "网关正常"
        if direct_ms is not None and proxy_ms is not None:
            summary = f"直连 {direct_ms} ms · 代理 {proxy_ms} ms"
        elif proxy_ms is not None:
            summary = f"代理 {proxy_ms} ms"
        else:
            summary = "链路正常"

    return {
        "level": level,
        "label": label,
        "summary": summary,
        "checkedAt": checked_at,
        "probing": probing,
        "checks": {
            "core": {
                "ok": core_ok,
                "version": core_version,
                "error": None if core_ok else "控制器无响应",
            },
            "direct": {
                "ok": direct_ok,
                "delayMs": direct_ms,
                "error": direct.get("error"),
            },
            "proxy": {
                "ok": proxy_ok,
                "delayMs": proxy_ms,
                "entryGroup": proxy.get("entryGroup"),
                "exitNode": proxy.get("exitNode"),
                "chain": list(proxy.get("chain") or []),
                "error": proxy.get("error"),
            },
            "database": {
                "ok": db_ok,
                "error": None if db_ok else "数据库不可用",
            },
        },
        "activeSource": copy.deepcopy(active_source) if active_source else None,
    }


class HealthMonitor:
    """Thread-safe in-memory health prober for the Mihomo gateway and active subscriptions."""

    def __init__(
        self,
        *,
        mihomo: Any,
        collector: Any,
        db_check_fn: Callable[[], bool],
        active_mapping_fn: Callable[[], tuple[str | None, str | None, dict[str, list[str]]]],
        cooldown_seconds: float = MANUAL_GATEWAY_COOLDOWN_SECONDS,
    ) -> None:
        self.mihomo = mihomo
        self.collector = collector
        self.db_check_fn = db_check_fn
        self.active_mapping_fn = active_mapping_fn
        self.cooldown_seconds = cooldown_seconds
        self._state_lock = threading.Lock()
        self._gateway_lock = asyncio.Lock()
        self._sub_lock = asyncio.Lock()
        self._last_gateway_probe_mono: float = 0.0
        self._sub_probes: dict[str, dict[str, Any]] = {}
        self._gateway_state: dict[str, Any] = aggregate_gateway_health(
            core_ok=bool(getattr(collector, "online", False)),
            core_version=str(getattr(collector, "version", "") or ""),
            direct={"ok": None, "delayMs": None, "error": None},
            proxy={
                "ok": None,
                "delayMs": None,
                "entryGroup": None,
                "exitNode": None,
                "chain": [],
                "error": None,
            },
            db_ok=True,
            active_source=None,
            checked_at=None,
            probing=True,
        )

    def _build_active_source_summary(
        self,
        source_name: str | None,
        source_kind: str | None,
        sub_to_names: dict[str, list[str]],
        sub_probes: dict[str, dict[str, Any]],
    ) -> dict[str, Any] | None:
        if not source_name:
            return None
        total_nodes = sum(len(names) for names in sub_to_names.values())
        tested_nodes = 0
        alive_nodes = 0
        delays: list[int] = []
        for sid in sub_to_names:
            probe = sub_probes.get(sid)
            if not isinstance(probe, dict):
                continue
            tested_nodes += int(probe.get("testedNodes") or 0)
            alive_nodes += int(probe.get("aliveNodes") or 0)
            for value in probe.get("delays") or []:
                if isinstance(value, (int, float)) and value > 0:
                    delays.append(int(value))
        return {
            "name": source_name,
            "kind": source_kind,
            "aliveNodes": alive_nodes if tested_nodes > 0 else None,
            "testedNodes": tested_nodes,
            "totalNodes": total_nodes,
            "medianDelayMs": int(round(statistics.median(delays))) if delays else None,
        }

    async def _probe_target_urls(
        self,
        proxy_name: str,
        urls: tuple[str, ...],
        timeout_ms: int,
    ) -> tuple[bool, int | None, str | None]:
        last_error: str | None = None
        for url in urls:
            try:
                delay = await self.mihomo.test_delay(proxy_name, url=url, timeout_ms=timeout_ms)
                if delay is not None and delay > 0:
                    return True, int(delay), None
                last_error = "无有效响应"
            except (httpx.HTTPError, RuntimeError, ValueError) as exc:
                last_error = str(exc) or "探针超时"
        return False, None, last_error or "探针超时"

    async def probe_gateway(self, force: bool = False) -> dict[str, Any]:
        """Run a 3-tier gateway probe (core, DIRECT, active proxy entry) + DB check."""
        async with self._gateway_lock:
            now_mono = time.monotonic()
            with self._state_lock:
                cached = copy.deepcopy(self._gateway_state)
                last_mono = self._last_gateway_probe_mono

            if (
                force
                and cached.get("checkedAt") is not None
                and cached["checks"]["core"].get("ok") is True
                and (now_mono - last_mono) < self.cooldown_seconds
            ):
                return self.gateway_snapshot()

            with self._state_lock:
                self._gateway_state["probing"] = True

            core_ok = False
            proxies: dict[str, Any] = {}
            try:
                payload = await self.mihomo.get("/proxies")
                if isinstance(payload, dict):
                    proxies = payload.get("proxies") or {}
                    core_ok = True
            except (httpx.HTTPError, RuntimeError, ValueError):
                core_ok = False

            try:
                db_ok = bool(await asyncio.to_thread(self.db_check_fn))
            except Exception:
                db_ok = False

            try:
                source_name, source_kind, sub_to_names = await asyncio.to_thread(self.active_mapping_fn)
            except Exception:
                source_name, source_kind, sub_to_names = None, None, {}

            direct_check: dict[str, Any] = {"ok": None, "delayMs": None, "error": None}
            proxy_check: dict[str, Any] = {
                "ok": None,
                "delayMs": None,
                "entryGroup": None,
                "exitNode": None,
                "chain": [],
                "error": None,
            }

            if core_ok:
                entry_group, exit_node, chain = resolve_entry_chain(proxies)
                proxy_check["entryGroup"] = entry_group
                proxy_check["exitNode"] = exit_node
                proxy_check["chain"] = chain

                async def run_direct() -> tuple[bool, int | None, str | None]:
                    return await self._probe_target_urls("DIRECT", DIRECT_PROBE_URLS, DIRECT_TIMEOUT_MS)

                async def run_proxy() -> tuple[bool, int | None, str | None]:
                    if not entry_group:
                        return False, None, "未找到入口策略组"
                    return await self._probe_target_urls(entry_group, PROXY_PROBE_URLS, PROXY_TIMEOUT_MS)

                (d_ok, d_ms, d_err), (p_ok, p_ms, p_err) = await asyncio.gather(run_direct(), run_proxy())
                direct_check = {"ok": d_ok, "delayMs": d_ms, "error": None if d_ok else (d_err or "直连超时")}
                proxy_check.update({"ok": p_ok, "delayMs": p_ms, "error": None if p_ok else (p_err or "代理超时")})

            checked_at = int(time.time())
            version = str(getattr(self.collector, "version", "") or "")

            with self._state_lock:
                active_source = self._build_active_source_summary(
                    source_name, source_kind, sub_to_names, self._sub_probes
                )
                self._gateway_state = aggregate_gateway_health(
                    core_ok=core_ok,
                    core_version=version,
                    direct=direct_check,
                    proxy=proxy_check,
                    db_ok=db_ok,
                    active_source=active_source,
                    checked_at=checked_at,
                    probing=False,
                )
                self._last_gateway_probe_mono = time.monotonic()
                return copy.deepcopy(self._gateway_state)

    async def probe_active_subscriptions(
        self,
        target_sub_id: str | None = None,
    ) -> dict[str, dict[str, Any]]:
        """Probe leaf nodes of active gateway subscriptions via Mihomo delay API."""
        async with self._sub_lock:
            source_name, source_kind, sub_to_names = await asyncio.to_thread(self.active_mapping_fn)
            active_keys = set(sub_to_names.keys())

            with self._state_lock:
                for stale_id in list(self._sub_probes.keys()):
                    if stale_id not in active_keys:
                        self._sub_probes.pop(stale_id, None)

            if target_sub_id is not None:
                if target_sub_id not in sub_to_names:
                    return {}
                target_map = {target_sub_id: sub_to_names[target_sub_id]}
            else:
                target_map = dict(sub_to_names)

            if not target_map:
                self._refresh_gateway_active_source(source_name, source_kind, sub_to_names)
                return {}

            try:
                payload = await self.mihomo.get("/proxies")
            except (httpx.HTTPError, RuntimeError, ValueError):
                return {}

            proxies = payload.get("proxies") if isinstance(payload, dict) else {}
            if not isinstance(proxies, dict):
                return {}

            live_leaves = {
                str(name)
                for name, data in proxies.items()
                if isinstance(data, dict) and not isinstance(data.get("all"), list)
            }

            semaphore = asyncio.Semaphore(NODE_PROBE_CONCURRENCY)

            async def probe_leaf(node_name: str) -> int | None:
                async with semaphore:
                    try:
                        delay = await self.mihomo.test_delay(
                            node_name,
                            url=NODE_PROBE_URL,
                            timeout_ms=NODE_TIMEOUT_MS,
                        )
                        return int(delay) if delay and delay > 0 else None
                    except (httpx.HTTPError, RuntimeError, ValueError):
                        return None

            results: dict[str, dict[str, Any]] = {}
            checked_at = int(time.time())

            for sub_id, configured_names in target_map.items():
                seen: set[str] = set()
                matched_nodes: list[str] = []
                for raw_name in configured_names:
                    name = str(raw_name)
                    if name in seen or name not in live_leaves:
                        continue
                    seen.add(name)
                    matched_nodes.append(name)

                if matched_nodes:
                    raw_delays = await asyncio.gather(*(probe_leaf(name) for name in matched_nodes))
                    alive_delays = [int(ms) for ms in raw_delays if ms is not None and ms > 0]
                else:
                    alive_delays = []

                probe_result = {
                    "aliveNodes": len(alive_delays),
                    "testedNodes": len(matched_nodes),
                    "totalNodes": len(configured_names),
                    "medianDelayMs": int(round(statistics.median(alive_delays))) if alive_delays else None,
                    "bestDelayMs": min(alive_delays) if alive_delays else None,
                    "delays": alive_delays,
                    "checkedAt": checked_at,
                }
                results[sub_id] = probe_result

            with self._state_lock:
                for sub_id, probe_result in results.items():
                    self._sub_probes[sub_id] = probe_result
                self._refresh_gateway_active_source_locked(source_name, source_kind, sub_to_names)

            return copy.deepcopy(results)

    def _refresh_gateway_active_source(
        self,
        source_name: str | None,
        source_kind: str | None,
        sub_to_names: dict[str, list[str]],
    ) -> None:
        with self._state_lock:
            self._refresh_gateway_active_source_locked(source_name, source_kind, sub_to_names)

    def _refresh_gateway_active_source_locked(
        self,
        source_name: str | None,
        source_kind: str | None,
        sub_to_names: dict[str, list[str]],
    ) -> None:
        active_source = self._build_active_source_summary(
            source_name, source_kind, sub_to_names, self._sub_probes
        )
        checks = self._gateway_state["checks"]
        self._gateway_state = aggregate_gateway_health(
            core_ok=bool(checks["core"].get("ok")),
            core_version=str(checks["core"].get("version") or ""),
            direct=checks["direct"],
            proxy=checks["proxy"],
            db_ok=bool(checks["database"].get("ok", True)),
            active_source=active_source,
            checked_at=self._gateway_state.get("checkedAt"),
            probing=bool(self._gateway_state.get("probing")),
        )

    def gateway_snapshot(self) -> dict[str, Any]:
        """Return a thread-safe snapshot of the current gateway health state."""
        collector_online = bool(getattr(self.collector, "online", False))
        collector_version = str(getattr(self.collector, "version", "") or "")
        with self._state_lock:
            state = copy.deepcopy(self._gateway_state)

        if not collector_online and state["checks"]["core"].get("ok") is True:
            return aggregate_gateway_health(
                core_ok=False,
                core_version=collector_version or str(state["checks"]["core"].get("version") or ""),
                direct=state["checks"]["direct"],
                proxy=state["checks"]["proxy"],
                db_ok=bool(state["checks"]["database"].get("ok", True)),
                active_source=state.get("activeSource"),
                checked_at=state.get("checkedAt"),
                probing=False,
            )

        if collector_online and state.get("checkedAt") is None:
            return aggregate_gateway_health(
                core_ok=True,
                core_version=collector_version or str(state["checks"]["core"].get("version") or ""),
                direct=state["checks"]["direct"],
                proxy=state["checks"]["proxy"],
                db_ok=bool(state["checks"]["database"].get("ok", True)),
                active_source=state.get("activeSource"),
                checked_at=None,
                probing=True,
            )

        return state

    def subscription_probe(self, sub_id: str) -> dict[str, Any] | None:
        with self._state_lock:
            probe = self._sub_probes.get(str(sub_id))
            return copy.deepcopy(probe) if probe else None

    def all_subscription_probes(self) -> dict[str, dict[str, Any]]:
        with self._state_lock:
            return copy.deepcopy(self._sub_probes)

    async def probe_after_source_change(self) -> None:
        """Re-probe gateway and active subscription nodes shortly after a config reload."""
        try:
            await asyncio.sleep(1.5)
            await self.probe_gateway(force=True)
            await self.probe_active_subscriptions()
        except asyncio.CancelledError:
            raise
        except Exception:
            logger.exception("background health re-probe after source change failed")
