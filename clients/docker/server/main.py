from __future__ import annotations

import asyncio
import base64
import binascii
import hashlib
import hmac
import ipaddress
import json
import logging
import os
import re
import secrets
import sqlite3
import threading
import time
from collections import defaultdict, deque
from contextlib import asynccontextmanager, contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterator
from urllib.parse import quote, urljoin, urlparse
from zoneinfo import ZoneInfo

import httpx
import httpcore
import websockets
import yaml
from fastapi import Cookie, Depends, FastAPI, HTTPException, Query, Request, Response
from fastapi.responses import FileResponse, PlainTextResponse
from fastapi.staticfiles import StaticFiles
from .auth import AuthStore as AuthRepository
from .auth import LoginRateLimiter
from .config import Settings
from .database import connect as connect_database
from .database import migrate as migrate_database
from .health import HealthMonitor, evaluate_combo_health, evaluate_subscription_health
from .mihomo import MihomoClient
from .proxy_access import proxy_access, proxy_credentials
from .g94 import (
    G94_SUBSCRIPTION_USER_AGENT,
    G94Store,
    G94Supervisor,
    extract_install_script_url,
    inject_g94_direct_rules,
    is_g94_subscription_url,
    mantle_nodes_url_for,
    merge_g94_mantle_nodes,
    parse_install_script,
    parse_mantle_nodes_response,
    subscription_user_agent,
)
from .geoip import (
    COUNTRY_CODES,
    COUNTRY_FLAGS,
    ENGLISH_COUNTRY_NAMES,
    GeoIPResolver,
    city_of,
    country_of_city,
    install_mmdb_from_url,
    normalize_country,
)
from .schemas import (
    AISettingsRequest,
    ChangePasswordRequest,
    ComboRequest,
    ComboUpdateRequest,
    CreateUserRequest,
    CustomRuleRequest,
    CustomRuleUpdateRequest,
    DeviceAliasesRequest,
    G94BootstrapRequest,
    G94SettingsRequest,
    GitHubSyncRequest,
    LoginRequest,
    RuleMoveRequest,
    RuleSetReorderRequest,
    RuleSetRequest,
    RuleSetUpdateRequest,
    SmartResetRequest,
    StrategySelectRequest,
    SubscriptionRequest,
    SubscriptionAIAnalyzeRequest,
    SubscriptionFilterRequest,
    SubscriptionUpdateRequest,
    TrafficAnomalyResolveRequest,
    TrafficAnomalySettingsRequest,
    UpdateUserRequest,
)
from .subscription_ai import (
    AISettingsStore,
    MAX_NODE_NAME_LENGTH,
    SubscriptionAIAnalyzer,
    apply_node_filter,
    normalize_filter,
)
from .traffic_anomaly import (
    DEFAULT_WINDOW_SECONDS,
    TargetTrafficWindow,
    TrafficAnomalyAnalyzer,
    TrafficAnomalyStore,
    fallback_autonomous_decision,
    is_protected_target,
    normalized_target,
    target_rule,
)


logger = logging.getLogger("egresscope")


settings = Settings()
_mmdb_managed_path = settings.geoip_mmdb_path or str(Path(settings.data_dir) / "geoip" / "GeoLite2-City.mmdb")
geoip_resolver = GeoIPResolver(_mmdb_managed_path, settings.geoip_online_service)
DISPLAY_TIMEZONE = ZoneInfo(settings.timezone)
INFRASTRUCTURE_SOURCE_IPS = frozenset(
    address.strip() for address in settings.infrastructure_source_ips.split(",") if address.strip()
)
MIHOMO_FAKE_IP_NETWORKS = (
    ipaddress.ip_network("198.18.0.0/15"),
    ipaddress.ip_network("fc00::/7"),
)
DASHBOARD_TIMELINE_RANGES: dict[str, tuple[int, int, str]] = {
    "live": (15 * 60, 10, "%H:%M:%S"),
    "1h": (60 * 60, 60, "%H:%M"),
    "6h": (6 * 60 * 60, 5 * 60, "%H:%M"),
    "24h": (24 * 60 * 60, 15 * 60, "%H:%M"),
    "7d": (7 * 24 * 60 * 60, 60 * 60, "%m-%d %H:%M"),
    "14d": (14 * 24 * 60 * 60, 2 * 60 * 60, "%m-%d %H:%M"),
    "month": (31 * 24 * 60 * 60, 24 * 60 * 60, "%m-%d"),
}
CONNECTION_HISTORY_RANGES = {
    "1h": 60 * 60,
    "6h": 6 * 60 * 60,
    "24h": 24 * 60 * 60,
    "7d": 7 * 24 * 60 * 60,
    "30d": 30 * 24 * 60 * 60,
}
TRAFFIC_LEDGER_RANGES = {
    "live": 15 * 60,
    "1h": 60 * 60,
    "6h": 6 * 60 * 60,
    "24h": 24 * 60 * 60,
    "7d": 7 * 24 * 60 * 60,
    "14d": 14 * 24 * 60 * 60,
    "month": 30 * 24 * 60 * 60,
}
TRAFFIC_LEDGER_SIGNIFICANT_BYTES = 1024**2
CONNECTION_SESSION_RETENTION_DAYS = 32
TRAFFIC_LEDGER_QUERY_SEMAPHORE = asyncio.Semaphore(1)
TRAFFIC_LEDGER_CACHE_TTL_SECONDS = 2.0
TRAFFIC_LEDGER_CACHE_MAX_ENTRIES = 64
_traffic_ledger_cache: dict[tuple[Any, ...], tuple[float, dict[str, Any]]] = {}


def _is_infrastructure_source(address: str) -> bool:
    """Return whether an observed source belongs to mihomo/Docker, not an end device."""
    return address in INFRASTRUCTURE_SOURCE_IPS


def _display_datetime(timestamp: int | float | None = None) -> datetime:
    return datetime.now(DISPLAY_TIMEZONE) if timestamp is None else datetime.fromtimestamp(timestamp, DISPLAY_TIMEZONE)


@contextmanager
def _db() -> Iterator[sqlite3.Connection]:
    legacy_path = settings.data_dir / "ssslab-proxy.db"
    database_path = legacy_path if legacy_path.exists() else settings.data_dir / "egresscope.db"
    connection = connect_database(database_path)
    try:
        with connection:
            yield connection
    finally:
        connection.close()


def _record_audit(
    actor_id: int | None,
    action: str,
    resource_type: str,
    resource_id: str | None,
    result: str = "ok",
    detail: dict[str, Any] | None = None,
) -> None:
    with _db() as connection:
        connection.execute(
            "INSERT INTO audit_log(actor_id,action,resource_type,resource_id,result,detail_json,created_at) VALUES(?,?,?,?,?,?,?)",
            (actor_id, action, resource_type, resource_id, result, json.dumps(detail or {}, ensure_ascii=False, separators=(",", ":")), int(time.time())),
        )


def _record_gateway_event(
    level: str,
    category: str,
    title: str,
    message: str = "",
    detail: dict[str, Any] | None = None,
    event_key: str | None = None,
) -> None:
    normalized_level = level if level in {"info", "warning", "error"} else "info"
    now = int(time.time())
    with _db() as connection:
        connection.execute(
            """
            INSERT OR IGNORE INTO gateway_events(event_key,level,category,title,message,detail_json,created_at)
            VALUES(?,?,?,?,?,?,?)
            """,
            (
                event_key,
                normalized_level,
                category[:40],
                title[:120],
                message[:1200],
                json.dumps(detail or {}, ensure_ascii=False, separators=(",", ":")),
                now,
            ),
        )
        connection.execute(
            "DELETE FROM gateway_events WHERE created_at < ?",
            (now - max(1, settings.event_retention_days) * 86400,),
        )


def _calendar_start(period: str, timestamp: int | float | None = None) -> int:
    current = _display_datetime(timestamp)
    if period == "day":
        start = current.replace(hour=0, minute=0, second=0, microsecond=0)
    elif period == "month":
        start = current.replace(day=1, hour=0, minute=0, second=0, microsecond=0)
    elif period == "year":
        start = current.replace(month=1, day=1, hour=0, minute=0, second=0, microsecond=0)
    else:
        raise ValueError(f"unsupported calendar period: {period}")
    return int(start.timestamp())


def _range_window(range_key: str, now: int | None = None) -> tuple[int, int, int, str]:
    current = int(time.time()) if now is None else now
    seconds, bucket_seconds, time_format = DASHBOARD_TIMELINE_RANGES[range_key]
    start = _calendar_start("month", current) if range_key == "month" else current - seconds
    return start, max(1, current - start), bucket_seconds, time_format


def _traffic_timeline(rows: list[Any], time_format: str) -> list[dict[str, Any]]:
    """Return consumed bytes per bucket; never turn historical traffic into an average rate."""
    return [
        {
            "time": _display_datetime(int(row["bucket"])).strftime(time_format),
            "up": int(row["up"] or 0),
            "down": int(row["down"] or 0),
        }
        for row in rows
    ]


def _traffic_summary(rows: list[Any]) -> dict[str, int]:
    up = sum(int(row["up"] or 0) for row in rows)
    down = sum(int(row["down"] or 0) for row in rows)
    return {"up": up, "down": down, "traffic": up + down}


def _region_of_node(node_name: str) -> str:
    """从出口节点名提取地区标签（国家-城市）；城市缺省或与城邦同名时只保留国家。"""
    name = str(node_name or "").strip()
    country = _subscription_region(name) or ""
    city = city_of(name) or ""
    if not country and not city:
        return "未归类"
    return country if (not city or city == country) else f"{country}-{city}"


def _exclusive_exit_usage(rows: list[Any], expected_total: int) -> list[dict[str, Any]]:
    """Collapse each complete path into one mutually exclusive leaf exit mode.

    出口粒度精确到地区（国家-城市），而非策略组或具体节点名：在“最佳/智能”轮换策略下
    节点会轮转、项目数会随节点数膨胀，地区组合则稳定且可读。
    """
    usage: dict[str, int] = defaultdict(int)
    for row in rows:
        raw_chain = str(row["chain"] or "")
        try:
            parsed = json.loads(raw_chain)
            chain = [str(item) for item in parsed] if isinstance(parsed, list) else [raw_chain]
        except (json.JSONDecodeError, TypeError):
            chain = [raw_chain]
        cleaned = [_clean_name(item) for item in chain if item]
        if "DIRECT" in cleaned:
            exit_mode = "DIRECT"
        elif "出口探测" in cleaned:
            # 探测链路流量单归为一项，避免按逐个出口节点散列到图例里撑爆图表。
            exit_mode = "出口探测"
        else:
            exit_mode = _region_of_node(cleaned[-1] if cleaned else "")
        usage[exit_mode] += int(row["total"] or 0)

    attributed_total = sum(usage.values())
    if expected_total > attributed_total:
        usage["历史未细分"] += expected_total - attributed_total
    denominator = sum(usage.values()) or 1
    return [
        {"name": name, "value": value, "percent": round(value / denominator * 100, 1)}
        for name, value in sorted(usage.items(), key=lambda item: item[1], reverse=True)
        if value > 0
    ]


def _backfill_daily_rollups(connection: sqlite3.Connection) -> None:
    """Repair recent rollups from raw rows without replacing the oldest partial-retention day."""
    first_full_day = _calendar_start("day", int(time.time()) - settings.retention_days * 86400) + 86400
    current_day = _calendar_start("day", int(time.time()))
    # Bound each GROUP BY to one calendar day. A single retention-wide aggregate can
    # make SQLite spill hundreds of megabytes to /tmp and prevent an otherwise
    # healthy appliance from starting when the container uses a small tmpfs.
    day_start = first_full_day
    while day_start <= current_day:
        day_end = day_start + 86400
        connection.execute(
            """
            INSERT OR REPLACE INTO traffic_daily_rollups(day_start,device,chain,up_bytes,down_bytes,active_peak,samples)
            SELECT ?, device, chain, SUM(up_bytes), SUM(down_bytes), MAX(active), COUNT(*)
            FROM traffic_samples WHERE ts >= ? AND ts < ?
            GROUP BY device, chain
            """,
            (day_start, day_start, day_end),
        )
        connection.execute(
            """
            INSERT OR REPLACE INTO traffic_detail_daily_rollups(day_start,device,service,host,exit_mode,up_bytes,down_bytes,connections)
            SELECT ?, device, service, host, exit_mode, SUM(up_bytes), SUM(down_bytes), SUM(connections)
            FROM traffic_detail_samples WHERE ts >= ? AND ts < ?
            GROUP BY device, service, host, exit_mode
            """,
            (day_start, day_start, day_end),
        )
        day_start = day_end


class AuthStore(AuthRepository):
    """Compatibility composition wrapper; implementation lives in server.auth."""

    def __init__(self) -> None:
        super().__init__(lambda: settings, _db, migrate_database, _backfill_daily_rollups)


auth = AuthStore()
login_limiter = LoginRateLimiter()
password_change_limiter = LoginRateLimiter(attempts=5, window_seconds=300)


mihomo = MihomoClient(settings.controller_url, settings.controller_secret, settings.smart_url)


RULE_OPTIONS = {"no-resolve"}
RULE_BUILTIN_POLICIES = {"DIRECT", "REJECT", "REJECT-DROP", "PASS"}


def _rule_parts(content: str) -> list[str]:
    """Split a mihomo rule without breaking commas inside logical expressions."""
    parts: list[str] = []
    start = 0
    depth = 0
    quote_char = ""
    escaped = False
    for index, char in enumerate(content):
        if escaped:
            escaped = False
            continue
        if char == "\\":
            escaped = True
            continue
        if quote_char:
            if char == quote_char:
                quote_char = ""
            continue
        if char in {"'", '"'}:
            quote_char = char
        elif char == "(":
            depth += 1
        elif char == ")":
            depth = max(0, depth - 1)
        elif char == "," and depth == 0:
            parts.append(content[start:index].strip())
            start = index + 1
    parts.append(content[start:].strip())
    return parts


def _parsed_rule(content: str) -> dict[str, Any]:
    parts = _rule_parts(content)
    rule_type = parts[0].upper() if parts and parts[0] else "UNKNOWN"
    option_start = len(parts)
    while option_start > 1 and parts[option_start - 1].lower() in RULE_OPTIONS:
        option_start -= 1
    policy_index = option_start - 1
    policy = parts[policy_index] if policy_index >= 1 else ""
    matcher = ",".join(parts[1:policy_index]) if policy_index > 1 else ""
    return {"type": rule_type, "matcher": matcher, "policy": policy, "options": parts[option_start:]}


RULE_TYPE_ALIASES = {
    "RULESET": "RULE-SET",
    "DOMAIN": "DOMAIN",
    "DOMAINSUFFIX": "DOMAIN-SUFFIX",
    "DOMAINKEYWORD": "DOMAIN-KEYWORD",
    "DOMAINREGEX": "DOMAIN-REGEX",
    "GEOSITE": "GEOSITE",
    "GEOIP": "GEOIP",
    "IPCIDR": "IP-CIDR",
    "IPCIDR6": "IP-CIDR6",
    "SRCIPCIDR": "SRC-IP-CIDR",
    "DSTPORT": "DST-PORT",
    "SRCPORT": "SRC-PORT",
    "PROCESSNAME": "PROCESS-NAME",
    "PROCESSPATH": "PROCESS-PATH",
    "NETWORK": "NETWORK",
    "MATCH": "MATCH",
    "AND": "AND",
    "OR": "OR",
    "NOT": "NOT",
}

RULE_TYPE_LABELS = {
    "RULE-SET": "规则集",
    "DOMAIN": "域名",
    "DOMAIN-SUFFIX": "域名后缀",
    "DOMAIN-KEYWORD": "域名关键词",
    "DOMAIN-REGEX": "域名正则",
    "GEOSITE": "GeoSite",
    "GEOIP": "GeoIP",
    "IP-CIDR": "目标网段",
    "IP-CIDR6": "IPv6 网段",
    "SRC-IP-CIDR": "来源网段",
    "DST-PORT": "目标端口",
    "SRC-PORT": "来源端口",
    "PROCESS-NAME": "进程名称",
    "PROCESS-PATH": "进程路径",
    "NETWORK": "网络类型",
    "MATCH": "最终匹配",
}


def _canonical_rule_type(value: str) -> str:
    raw = re.sub(r"[^A-Za-z0-9]", "", value or "").upper()
    return RULE_TYPE_ALIASES.get(raw, (value or "UNKNOWN").upper())


SUBSCRIPTION_MAX_BYTES = 8 * 1024 * 1024
SUBSCRIPTION_REFRESH_SEMAPHORE = asyncio.Semaphore(4)
MAX_SUBSCRIPTIONS_PER_USER = 32
SUBSCRIPTION_TYPES = {"ss", "ssr", "vmess", "vless", "trojan", "anytls", "hysteria", "hysteria2", "tuic", "socks5", "http"}
REGION_HINTS: dict[str, tuple[str, ...]] = {
    "香港": ("香港", "hong kong", "🇭🇰"),
    "日本": ("日本", "japan", "tokyo", "osaka", "🇯🇵"),
    "美国": ("美国", "united states", "los angeles", "san jose", "seattle", "🇺🇸", "🇺🇲"),
    "新加坡": ("新加坡", "狮城", "singapore", "🇸🇬"),
    "英国": ("英国", "united kingdom", "london", "🇬🇧"),
    "台湾": ("台湾", "taiwan", "🇹🇼", "🇨🇳"),
    "德国": ("德国", "germany", "berlin", "🇩🇪"),
}


def _subscription_region(name: str) -> str | None:
    lowered = name.casefold()
    # 国旗是供应商节点名中最稳定的国家信号；按 Unicode 区域指示符还原 ISO，
    # 因而无需为每个国家手写 emoji。项目沿用既有约定：🇨🇳 节点表示台湾出口。
    for index in range(len(name) - 1):
        first, second = ord(name[index]), ord(name[index + 1])
        if 0x1F1E6 <= first <= 0x1F1FF and 0x1F1E6 <= second <= 0x1F1FF:
            iso = chr(ord("A") + first - 0x1F1E6) + chr(ord("A") + second - 0x1F1E6)
            country = COUNTRY_CODES.get(iso) or ("台湾" if iso == "CN" else None)
            if country:
                return country

    # 兼容既有常见国家关键词；拉丁文本使用 token 边界，避免诸如 “research”
    # 误命中短代码或英文片段。
    for region, hints in REGION_HINTS.items():
        for hint in hints:
            folded = hint.casefold()
            if any("a" <= character <= "z" for character in folded):
                if re.search(rf"(?<![a-z0-9]){re.escape(folded)}(?![a-z0-9])", lowered):
                    return region
            elif folded in lowered:
                return region

    # 节点名只有城市/IATA 机房码时，用已验证的城市词表反推国家。
    city_country = country_of_city(city_of(name))
    if city_country:
        return city_country

    for country in COUNTRY_CODES.values():
        if country in name:
            return country
    for english, country in ENGLISH_COUNTRY_NAMES.items():
        if re.search(rf"(?<![a-z0-9]){re.escape(english)}(?![a-z0-9])", lowered):
            return country
    return None


def _surge_bool(value: str) -> bool:
    return value.strip().lower() in {"1", "true", "yes", "on"}


def _surge_proxy(name: str, value: str) -> dict[str, Any] | None:
    parts = [item.strip() for item in value.split(",")]
    if len(parts) < 3:
        return None
    proxy_type = parts[0].lower()
    if proxy_type == "direct":
        return None
    if proxy_type not in SUBSCRIPTION_TYPES:
        return None
    try:
        port = int(parts[2])
    except ValueError:
        return None
    parameters = {key.strip().lower(): item.strip() for part in parts[3:] if "=" in part for key, item in [part.split("=", 1)]}
    proxy: dict[str, Any] = {"name": name.strip(), "type": proxy_type, "server": parts[1], "port": port}
    if proxy_type == "ss":
        proxy.update({"cipher": parameters.get("encrypt-method", parameters.get("cipher", "aes-256-gcm")), "password": parameters.get("password", "")})
    elif proxy_type in {"trojan", "anytls", "hysteria", "hysteria2"}:
        proxy["password"] = parameters.get("password", parameters.get("auth", ""))
    elif proxy_type in {"vmess", "vless"}:
        proxy["uuid"] = parameters.get("username", parameters.get("uuid", ""))
        if proxy_type == "vmess":
            try:
                proxy["alterId"] = int(parameters.get("alter-id", parameters.get("alterid", "0")) or 0)
            except ValueError:
                proxy["alterId"] = 0
            proxy["cipher"] = parameters.get("encrypt-method", parameters.get("cipher", "auto"))
    elif proxy_type in {"socks5", "http"}:
        if parameters.get("username"):
            proxy["username"] = parameters["username"]
        if parameters.get("password"):
            proxy["password"] = parameters["password"]
    for source, target in (("sni", "sni"), ("server-name", "servername"), ("client-fingerprint", "client-fingerprint"), ("network", "network")):
        if parameters.get(source):
            proxy[target] = parameters[source]
    for source, target in (("skip-cert-verify", "skip-cert-verify"), ("tfo", "tfo"), ("udp-relay", "udp"), ("tls", "tls")):
        if source in parameters:
            proxy[target] = _surge_bool(parameters[source])
    return proxy


def _normalize_subscription_nodes(nodes: Any) -> list[dict[str, Any]]:
    if not isinstance(nodes, list):
        raise ValueError("订阅中没有 proxies 节点列表")
    normalized: list[dict[str, Any]] = []
    names: set[str] = set()
    for raw in nodes:
        if not isinstance(raw, dict):
            continue
        node = dict(raw)
        name = str(node.get("name") or "").strip()
        proxy_type = str(node.get("type") or "").lower().strip()
        server = str(node.get("server") or "").strip()
        if len(name) > MAX_NODE_NAME_LENGTH:
            raise ValueError(f"节点名称最多允许 {MAX_NODE_NAME_LENGTH} 个字符")
        if any(ord(character) < 32 or ord(character) == 127 or character in "\u2028\u2029" for character in name + server):
            raise ValueError("节点名称和服务器地址不能包含控制字符")
        try:
            port = int(node.get("port") or 0)
        except (TypeError, ValueError):
            continue
        if not name or name in names or not proxy_type or not server or not 1 <= port <= 65535:
            continue
        node.update({"name": name, "type": proxy_type, "server": server, "port": port})
        names.add(name)
        normalized.append(node)
    if not normalized:
        raise ValueError("订阅中没有可用的 mihomo 节点")
    if len(normalized) > 2000:
        raise ValueError("单个订阅最多允许 2000 个节点")
    return normalized


def _parse_subscription(content: bytes) -> tuple[str, list[dict[str, Any]]]:
    text = content.decode("utf-8-sig", "replace").strip()
    if not text:
        raise ValueError("订阅内容为空")
    if re.search(r"^\[Proxy\]\s*$", text, re.MULTILINE | re.IGNORECASE):
        section = ""
        nodes: list[dict[str, Any]] = []
        for raw_line in text.splitlines():
            line = raw_line.strip()
            if line.startswith("[") and line.endswith("]"):
                section = line.casefold()
                continue
            if section != "[proxy]" or not line or line.startswith(("#", ";")) or "=" not in line:
                continue
            name, value = line.split("=", 1)
            parsed = _surge_proxy(name, value)
            if parsed:
                nodes.append(parsed)
        return "surge", _normalize_subscription_nodes(nodes)
    try:
        payload = yaml.safe_load(text)
    except yaml.YAMLError as exc:
        raise ValueError("订阅不是有效的 Surge 或 Mihomo 配置") from exc
    if isinstance(payload, dict) and isinstance(payload.get("proxies"), list):
        return "mihomo", _normalize_subscription_nodes(payload["proxies"])
    raise ValueError("目前支持 Surge 配置和包含 proxies 的 Mihomo/Clash YAML")


def _subscription_usage(value: str | None) -> dict[str, int]:
    result: dict[str, int] = {}
    for item in (value or "").split(";"):
        if "=" not in item:
            continue
        key, raw = item.split("=", 1)
        if key.strip() in {"upload", "download", "total", "expire"}:
            try:
                result[key.strip()] = int(raw.strip())
            except ValueError:
                continue
    return result


def _masked_subscription_url(value: str) -> str:
    parsed = urlparse(value)
    return f"{parsed.scheme}://{parsed.hostname or '未知来源'}/••••"


def _sanitized_subscription_error(exc: Exception, source_url: str) -> str:
    """Keep refresh diagnostics useful without exposing subscription credentials."""
    message = str(exc).strip() or "订阅刷新失败"
    message = message.replace(source_url, _masked_subscription_url(source_url))
    message = re.sub(
        r"https?://[^\s\"'<>]+",
        lambda match: _masked_subscription_url(match.group(0)),
        message,
        flags=re.IGNORECASE,
    )
    return message[:500]


def _overlay_subscription_nodes(config: dict[str, Any], nodes: list[dict[str, Any]]) -> dict[str, Any]:
    if not nodes:
        raise ValueError("订阅没有可用节点，请先刷新或调整节点过滤")
    old_nodes = [item for item in (config.get("proxies") or []) if isinstance(item, dict) and item.get("name")]
    old_names = {str(item["name"]) for item in old_nodes}
    new_names = [str(item["name"]) for item in nodes]
    group_names = {str(item.get("name")) for item in (config.get("proxy-groups") or []) if item.get("name")}
    collisions = sorted(group_names.intersection(new_names))
    if collisions:
        raise ValueError(f"订阅节点名称与策略组冲突：{collisions[0]}")
    config["proxies"] = nodes
    for group in config.get("proxy-groups") or []:
        members = group.get("proxies")
        if not isinstance(members, list):
            continue
        replaced = [str(item) for item in members if str(item) in old_names]
        if not replaced:
            continue
        preserved = [str(item) for item in members if str(item) not in old_names]
        region = _subscription_region(str(group.get("name") or ""))
        if region is None:
            member_regions = {_subscription_region(item) for item in replaced}
            member_regions.discard(None)
            region = next(iter(member_regions)) if len(member_regions) == 1 else None
        candidates = [name for name in new_names if region is None or _subscription_region(name) == region]
        if not candidates:
            # Keep regional policy references valid when a provider does not
            # cover that country. REJECT makes the missing exit unavailable;
            # it must never silently route through another country or DIRECT.
            group["proxies"] = preserved or ["REJECT"]
            continue
        group["proxies"] = list(dict.fromkeys([*preserved, *candidates]))
    return config


DELIVERY_TEST_URL = "https://www.gstatic.com/generate_204"
SURGE_DELIVERY_TEST_URL = "http://www.gstatic.com/generate_204"
REGION_EMOJIS = {**COUNTRY_FLAGS, "其他": "🌐"}
DELIVERY_MAIN_POLICY = "🚀 节点选择"
DELIVERY_MANUAL_POLICY = "🔧 手动切换"
DELIVERY_DIRECT_POLICY = "🎯 全球直连"
DELIVERY_REJECT_POLICY = "🛑 全球拦截"
DELIVERY_CLEAN_POLICY = "🍃 应用净化"
DELIVERY_FINAL_POLICY = "🐟 漏网之鱼"
DELIVERY_SERVICE_POLICIES = (
    "🌍 国外媒体",
    "📲 电报信息",
    "🍎 苹果服务",
    "💬 Ai平台",
    "📢 谷歌FCM",
    "📹 油管视频",
    "📺 哔哩哔哩",
    "Ⓜ️ 微软云盘",
    "🎮 游戏平台",
    "🌏 国内媒体",
    "🎥 奈飞视频",
    "Ⓜ️ 微软服务",
    "📺 巴哈姆特",
    "Ⓜ️ 微软Bing",
)


def _delivery_region_policy(region: str) -> str:
    return f"{REGION_EMOJIS.get(region, '🌐')} {region}"


def _delivery_rule_sets() -> list[dict[str, Any]]:
    """Load the shared, credential-free delivery rule catalog in its declared order."""
    try:
        payload = json.loads(settings.default_rule_sets_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise ValueError("无法读取交付规则集目录") from exc
    result: list[dict[str, Any]] = []
    for item in payload.get("ruleSets") or []:
        if not isinstance(item, dict) or not item.get("enabled", True):
            continue
        url = str(item.get("url") or "").strip()
        policy = str(item.get("policy") or "").strip()
        if not url.startswith(("https://", "http://")) or not policy:
            continue
        result.append(item)
    return result


def _delivery_policy(policy: str, regions: list[tuple[str, list[str]]]) -> str:
    """Fall back safely when a shared rule targets a region absent from this subscription."""
    available = {_delivery_region_policy(region) for region, _ in regions}
    regional = {_delivery_region_policy(region) for region in REGION_EMOJIS}
    return policy if policy not in regional or policy in available else DELIVERY_MAIN_POLICY


def _delivery_regions(nodes: list[dict[str, Any]]) -> list[tuple[str, list[str]]]:
    """Group nodes by the regions already understood by the gateway UI."""
    grouped: dict[str, list[str]] = defaultdict(list)
    other: list[str] = []
    for node in nodes:
        name = str(node.get("name") or "")
        region = _subscription_region(name)
        (grouped[region] if region else other).append(name)
    # COUNTRY_FLAGS follows the canonical ISO mapping order and includes every
    # country understood by the name/city classifier. Iterating REGION_HINTS
    # here used to silently drop newer countries such as Korea or France.
    result = [(region, grouped.pop(region)) for region in COUNTRY_FLAGS if grouped.get(region)]
    result.extend((region, names) for region, names in sorted(grouped.items()) if names)
    if other:
        result.append(("其他", other))
    return result


def _rule_provider_ext(fmt: str) -> str:
    return {"mrs": ".mrs", "yaml": ".yaml"}.get(str(fmt or "text").lower(), ".txt")


def _clash_delivery(name: str, nodes: list[dict[str, Any]]) -> str:
    regions = _delivery_regions(nodes)
    regional_groups = [_delivery_region_policy(region) for region, _ in regions]
    policy_choices = [DELIVERY_MAIN_POLICY, DELIVERY_DIRECT_POLICY, DELIVERY_MANUAL_POLICY, *regional_groups]
    proxy_groups: list[dict[str, Any]] = [
        {"name": DELIVERY_MAIN_POLICY, "type": "select", "proxies": [*regional_groups, DELIVERY_MANUAL_POLICY, "DIRECT"]},
        {"name": DELIVERY_MANUAL_POLICY, "type": "select", "proxies": [*[str(node["name"]) for node in nodes], "DIRECT"]},
    ]
    proxy_groups.extend({"name": policy, "type": "select", "proxies": policy_choices} for policy in DELIVERY_SERVICE_POLICIES)
    proxy_groups.extend(
        [
            {"name": DELIVERY_DIRECT_POLICY, "type": "select", "proxies": ["DIRECT", DELIVERY_MAIN_POLICY]},
            {"name": DELIVERY_REJECT_POLICY, "type": "select", "proxies": ["REJECT", DELIVERY_DIRECT_POLICY]},
            {"name": DELIVERY_CLEAN_POLICY, "type": "select", "proxies": ["REJECT", DELIVERY_DIRECT_POLICY]},
            {"name": DELIVERY_FINAL_POLICY, "type": "select", "proxies": policy_choices},
        ]
    )
    for region, members in regions:
        policy = _delivery_region_policy(region)
        smart_group = f"{policy}智能"
        best = f"{policy}最佳"
        balanced = f"{policy}均衡"
        proxy_groups.extend(
            [
                {"name": policy, "type": "select", "proxies": [smart_group, best, balanced, DELIVERY_MANUAL_POLICY]},
                {
                    "name": smart_group,
                    "type": "url-test",
                    "proxies": members,
                    "url": DELIVERY_TEST_URL,
                    "expected-status": 204,
                    "interval": 300,
                    "timeout": 5000,
                    "tolerance": 80,
                    "lazy": True,
                },
                {
                    "name": best,
                    "type": "url-test",
                    "proxies": members,
                    "url": DELIVERY_TEST_URL,
                    "expected-status": 204,
                    "interval": 300,
                    "timeout": 5000,
                    "tolerance": 80,
                    "lazy": True,
                },
                {
                    "name": balanced,
                    "type": "load-balance",
                    "proxies": members,
                    "url": DELIVERY_TEST_URL,
                    "expected-status": 204,
                    "interval": 300,
                    "timeout": 5000,
                    "strategy": "consistent-hashing",
                    "lazy": True,
                },
            ]
        )
    rule_providers: dict[str, dict[str, Any]] = {}
    rules: list[str] = []
    for item in _delivery_rule_sets():
        provider_id = "egresscope-" + hashlib.sha1(str(item.get("id") or item["url"]).encode()).hexdigest()[:12]
        fmt = str(item.get("format") or "text")
        rule_providers[provider_id] = {
            "type": "http",
            "url": str(item["url"]),
            "path": f"./ruleset/{provider_id}{_rule_provider_ext(fmt)}",
            "interval": max(300, int(item.get("interval") or 86400)),
            "behavior": item.get("behavior") or "classical",
            "format": fmt,
            "proxy": DELIVERY_MAIN_POLICY,
        }
        target_policy = _delivery_policy(str(item["policy"]), regions)
        rule_entry = f"RULE-SET,{provider_id},{target_policy},no-resolve" if item.get("noResolve") else f"RULE-SET,{provider_id},{target_policy}"
        rules.append(rule_entry)
    rules.extend((f"GEOIP,CN,{DELIVERY_DIRECT_POLICY}", f"MATCH,{DELIVERY_FINAL_POLICY}"))
    payload = {
        "mixed-port": 7890,
        "allow-lan": False,
        "mode": "rule",
        "log-level": "info",
        "ipv6": False,
        "unified-delay": True,
        "tcp-concurrent": True,
        "profile": {"store-selected": True},
        "dns": {
            "enable": True,
            "ipv6": False,
            "enhanced-mode": "fake-ip",
            "fake-ip-range": "198.18.0.1/16",
            "nameserver": ["119.29.29.29", "223.5.5.5", "https://dns.alidns.com/dns-query"],
        },
        "proxies": nodes,
        "proxy-groups": proxy_groups,
        "rule-providers": rule_providers,
        "rules": rules,
    }
    return yaml.safe_dump(payload, allow_unicode=True, sort_keys=False)


def _surge_scalar(value: Any) -> str:
    escaped: list[str] = []
    for character in str(value):
        codepoint = ord(character)
        if character == "\\":
            escaped.append("\\\\")
        elif character == ",":
            escaped.append("\\,")
        elif character == "\r":
            escaped.append("\\r")
        elif character == "\n":
            escaped.append("\\n")
        elif character == "\t":
            escaped.append("\\t")
        elif codepoint < 32 or codepoint == 127:
            escaped.append(f"\\x{codepoint:02x}")
        elif character in "\u2028\u2029":
            escaped.append(f"\\u{codepoint:04x}")
        else:
            escaped.append(character)
    return "".join(escaped)


def _surge_node_line(node: dict[str, Any]) -> str | None:
    """Render the protocols shared by mihomo and current Surge releases."""
    name = _surge_scalar(node["name"])
    proxy_type = str(node.get("type") or "").lower()
    server = _surge_scalar(node["server"])
    port = int(node["port"])
    parts = [proxy_type, server, str(port)]
    if proxy_type == "ss":
        parts.extend((f"encrypt-method={_surge_scalar(node.get('cipher', 'aes-256-gcm'))}", f"password={_surge_scalar(node.get('password', ''))}"))
    elif proxy_type in {"trojan", "anytls", "hysteria2"}:
        parts.append(f"password={_surge_scalar(node.get('password', ''))}")
    elif proxy_type == "vmess":
        parts.append(f"username={_surge_scalar(node.get('uuid', ''))}")
        if node.get("cipher"):
            parts.append(f"encrypt-method={_surge_scalar(node['cipher'])}")
    elif proxy_type in {"http", "socks5"}:
        if node.get("username"):
            parts.append(f"username={_surge_scalar(node['username'])}")
        if node.get("password"):
            parts.append(f"password={_surge_scalar(node['password'])}")
    elif proxy_type == "tuic":
        parts.append(f"token={_surge_scalar(node.get('token') or node.get('password') or '')}")
    else:
        return None
    if node.get("sni") or node.get("servername"):
        parts.append(f"sni={_surge_scalar(node.get('sni') or node.get('servername'))}")
    if "skip-cert-verify" in node:
        parts.append(f"skip-cert-verify={'true' if node['skip-cert-verify'] else 'false'}")
    if node.get("udp") and proxy_type in {"ss", "socks5"}:
        parts.append("udp-relay=true")
    if node.get("tfo"):
        parts.append("tfo=true")
    if proxy_type == "anytls":
        parts.append("reuse=true")
    return f"{name} = {', '.join(parts)}"


def _surge_delivery(name: str, nodes: list[dict[str, Any]], managed_url: str | None = None) -> str:
    rendered = [(node, _surge_node_line(node)) for node in nodes]
    supported_nodes = [node for node, line in rendered if line]
    proxy_lines = [line for _, line in rendered if line]
    if not proxy_lines:
        raise ValueError("该订阅没有 Surge 支持的节点协议")
    regions = _delivery_regions(supported_nodes)
    regional_groups = [_delivery_region_policy(region) for region, _ in regions]
    policy_choices = [DELIVERY_MAIN_POLICY, DELIVERY_DIRECT_POLICY, DELIVERY_MANUAL_POLICY, *regional_groups]
    node_names = [_surge_scalar(node["name"]) for node in supported_nodes]
    group_lines = [
        f"{DELIVERY_MAIN_POLICY} = select, {', '.join([*regional_groups, DELIVERY_MANUAL_POLICY, 'DIRECT'])}",
        f"{DELIVERY_MANUAL_POLICY} = select, {', '.join([*node_names, 'DIRECT'])}",
    ]
    group_lines.extend(f"{policy} = select, {', '.join(policy_choices)}" for policy in DELIVERY_SERVICE_POLICIES)
    group_lines.extend(
        [
            f"{DELIVERY_DIRECT_POLICY} = select, DIRECT, {DELIVERY_MAIN_POLICY}",
            f"{DELIVERY_REJECT_POLICY} = select, REJECT, {DELIVERY_DIRECT_POLICY}",
            f"{DELIVERY_CLEAN_POLICY} = select, REJECT, {DELIVERY_DIRECT_POLICY}",
            f"{DELIVERY_FINAL_POLICY} = select, {', '.join(policy_choices)}",
        ]
    )
    for region, members in regions:
        policy = _delivery_region_policy(region)
        best = f"{policy}最佳"
        sticky = f"{policy}智能"
        escaped_members = [_surge_scalar(member) for member in members]
        group_lines.extend(
            [
                f"{policy} = select, {best}, {sticky}, {DELIVERY_MANUAL_POLICY}",
                f"{best} = url-test, {', '.join(escaped_members)}, url={SURGE_DELIVERY_TEST_URL}, interval=300, tolerance=80, timeout=5",
                f"{sticky} = load-balance, {', '.join(escaped_members)}, url={SURGE_DELIVERY_TEST_URL}, interval=300, timeout=5, persistent=true",
            ]
        )
    rule_lines = [
        f"RULE-SET,{item['url']},{_delivery_policy(str(item['policy']), regions)},update-interval={max(300, int(item.get('interval') or 86400))}"
        for item in _delivery_rule_sets()
    ]
    preamble = [f"#!MANAGED-CONFIG {managed_url} interval=86400 strict=true", ""] if managed_url else []
    return "\n".join(
        [
            *preamble,
            "[General]",
            "loglevel = notify",
            "dns-server = system, 119.29.29.29, 223.5.5.5",
            "test-timeout = 5",
            "skip-proxy = 127.0.0.1, localhost, *.local, 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 100.64.0.0/10",
            "tun-excluded-routes = 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 100.64.0.0/10",
            "ipv6 = false",
            "",
            "[Proxy]",
            *proxy_lines,
            "",
            "[Proxy Group]",
            *group_lines,
            "",
            "[Rule]",
            *rule_lines,
            f"GEOIP,CN,{DELIVERY_DIRECT_POLICY}",
            f"FINAL,{DELIVERY_FINAL_POLICY}",
            "",
        ]
    )


def _subscription_host_key(hostname: str) -> str:
    return hostname.encode("idna").decode("ascii").casefold()


async def _resolve_subscription_target(value: str) -> tuple[str, tuple[str, ...]]:
    parsed = urlparse(value.strip())
    if parsed.scheme not in {"http", "https"} or not parsed.hostname or parsed.username or parsed.password:
        raise ValueError("订阅地址必须是公开的 HTTP/HTTPS URL")
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    try:
        allowed_ports = {int(item.strip()) for item in settings.subscription_allowed_ports.split(",") if item.strip()}
    except ValueError as exc:
        raise RuntimeError("EGRESSCOPE_SUBSCRIPTION_ALLOWED_PORTS contains a non-numeric port") from exc
    if port not in allowed_ports:
        raise ValueError(f"订阅地址端口 {port} 不在允许列表中")
    try:
        addresses = await asyncio.get_running_loop().getaddrinfo(parsed.hostname, port, type=0)
    except OSError as exc:
        raise ValueError("订阅域名无法解析") from exc
    resolved: set[str] = set()
    fake_ip = False
    for address in {item[4][0] for item in addresses}:
        parsed_address = ipaddress.ip_address(address.split("%", 1)[0])
        if parsed_address.is_global:
            resolved.add(str(parsed_address))
        elif any(parsed_address in network for network in MIHOMO_FAKE_IP_NETWORKS):
            fake_ip = True
        else:
            raise ValueError("订阅地址不能指向局域网、回环或保留地址")
    if fake_ip:
        resolved = set(await _validate_fake_ip_hostname(parsed.hostname))
    if not resolved:
        raise ValueError("订阅域名没有可用的公网地址")
    return value.strip(), tuple(sorted(resolved))


async def _validate_subscription_url(value: str) -> str:
    validated, _ = await _resolve_subscription_target(value)
    return validated


async def _validate_fake_ip_hostname(hostname: str) -> tuple[str, ...]:
    """Resolve a mihomo Fake-IP hostname through public DoH without weakening SSRF checks."""
    resolvers = (
        ("https://cloudflare-dns.com/dns-query", {"Accept": "application/dns-json"}),
        ("https://dns.google/resolve", {}),
    )
    async with httpx.AsyncClient(timeout=8, follow_redirects=False, trust_env=False, headers={"User-Agent": "Egresscope/0.2"}) as client:
        for endpoint, headers in resolvers:
            resolved: set[ipaddress.IPv4Address | ipaddress.IPv6Address] = set()
            try:
                for record_type in ("A", "AAAA"):
                    response = await client.get(endpoint, params={"name": hostname, "type": record_type}, headers=headers)
                    response.raise_for_status()
                    payload = response.json()
                    for answer in payload.get("Answer") or []:
                        try:
                            resolved.add(ipaddress.ip_address(str(answer.get("data") or "").rstrip(".")))
                        except ValueError:
                            continue
                if not resolved:
                    continue
                if any(not address.is_global for address in resolved):
                    raise ValueError("订阅地址的真实 DNS 记录指向局域网、回环或保留地址")
                return tuple(sorted(str(address) for address in resolved))
            except ValueError:
                raise
            except (httpx.HTTPError, json.JSONDecodeError, TypeError):
                continue
    raise ValueError("订阅域名使用 Fake-IP，但公网 DNS 复核暂时失败")


class _PinnedNetworkBackend(httpcore.AsyncNetworkBackend):
    """Resolve subscription hosts only to addresses validated by the application."""

    def __init__(self, pins: dict[str, tuple[str, ...]]) -> None:
        self.pins = pins
        self.backend = httpcore.AnyIOBackend()
        self._offsets: dict[str, int] = defaultdict(int)

    async def connect_tcp(
        self,
        host: str,
        port: int,
        timeout: float | None = None,
        local_address: str | None = None,
        socket_options: Any = None,
    ) -> httpcore.AsyncNetworkStream:
        key = _subscription_host_key(host.decode() if isinstance(host, bytes) else host)
        addresses = self.pins.get(key)
        if not addresses:
            raise OSError("subscription host was not validated")
        offset = self._offsets[key] % len(addresses)
        self._offsets[key] += 1
        return await self.backend.connect_tcp(
            addresses[offset],
            port,
            timeout=timeout,
            local_address=local_address,
            socket_options=socket_options,
        )

    async def connect_unix_socket(self, path: str, timeout: float | None = None, socket_options: Any = None) -> httpcore.AsyncNetworkStream:
        raise OSError("unix sockets are not allowed for subscription downloads")

    async def sleep(self, seconds: float) -> None:
        await self.backend.sleep(seconds)


class _PinnedHTTPTransport(httpx.AsyncHTTPTransport):
    def __init__(self, pins: dict[str, tuple[str, ...]]) -> None:
        self._pool = httpcore.AsyncConnectionPool(
            ssl_context=httpx.create_ssl_context(),
            max_connections=8,
            max_keepalive_connections=4,
            keepalive_expiry=5,
            network_backend=_PinnedNetworkBackend(pins),
        )


async def _download_subscription(value: str, user_agent: str | None = None) -> tuple[bytes, dict[str, int]]:
    current = value.strip()
    pins: dict[str, tuple[str, ...]] = {}
    transport = _PinnedHTTPTransport(pins)
    timeout = httpx.Timeout(30, connect=10)
    ua = user_agent or subscription_user_agent(current)
    async with httpx.AsyncClient(transport=transport, timeout=timeout, follow_redirects=False, headers={"User-Agent": ua}) as client:
        for _ in range(6):
            current, addresses = await _resolve_subscription_target(current)
            hostname = urlparse(current).hostname
            assert hostname is not None
            pins[_subscription_host_key(hostname)] = addresses
            async with client.stream("GET", current) as response:
                if response.status_code in {301, 302, 303, 307, 308}:
                    location = response.headers.get("location")
                    if not location:
                        raise ValueError("订阅重定向缺少目标地址")
                    current = urljoin(current, location)
                    continue
                if response.status_code >= 400:
                    raise ValueError(f"订阅源返回 HTTP {response.status_code}")
                declared_size = response.headers.get("content-length")
                if declared_size:
                    try:
                        declared_exceeds_limit = int(declared_size) > SUBSCRIPTION_MAX_BYTES
                    except ValueError:
                        declared_exceeds_limit = False
                    if declared_exceeds_limit:
                        raise ValueError("订阅内容超过 8 MiB 限制")
                content = bytearray()
                async for chunk in response.aiter_bytes():
                    content.extend(chunk)
                    if len(content) > SUBSCRIPTION_MAX_BYTES:
                        raise ValueError("订阅内容超过 8 MiB 限制")
                return bytes(content), _subscription_usage(response.headers.get("subscription-userinfo"))
    raise ValueError("订阅重定向次数过多")


async def _download_g94_mantle_nodes(subscription_url: str) -> list[dict[str, Any]]:
    mantle_url = mantle_nodes_url_for(subscription_url)
    if not mantle_url:
        return []
    try:
        content, _ = await _download_subscription(mantle_url, user_agent=G94_SUBSCRIPTION_USER_AGENT)
        return parse_mantle_nodes_response(content)
    except Exception:
        logger.warning("failed to fetch G94 mantle nodes for subscription", exc_info=True)
        return []


class SubscriptionStore:
    def _row(self, subscription_id: str) -> sqlite3.Row | None:
        with _db() as connection:
            return connection.execute(
                "SELECT subscriptions.*, users.username owner_name FROM subscriptions JOIN users ON users.id = subscriptions.owner_id WHERE subscriptions.id = ?",
                (subscription_id,),
            ).fetchone()

    @staticmethod
    def _authorize(row: sqlite3.Row | None, user: dict[str, Any]) -> sqlite3.Row:
        if row is None or (user["role"] != "admin" and int(row["owner_id"]) != int(user["id"])):
            raise KeyError("subscription")
        return row

    @staticmethod
    def _public(row: sqlite3.Row) -> dict[str, Any]:
        usage = json.loads(row["usage_json"] or "{}")
        nodes = json.loads(row["payload_json"] or "[]")
        raw_nodes = json.loads(row["raw_payload_json"] or row["payload_json"] or "[]")
        filter_config = normalize_filter(json.loads(row["filter_json"] or "{}"))
        _, filter_preview = apply_node_filter(raw_nodes, filter_config, allow_empty=True)
        ai_analysis = json.loads(row["ai_analysis_json"] or "{}")
        return {
            "id": row["id"], "ownerId": row["owner_id"], "owner": row["owner_name"], "name": row["name"],
            "maskedUrl": _masked_subscription_url(row["url"]), "interval": row["interval_seconds"], "enabled": bool(row["enabled"]),
            "gatewayEnabled": bool(row["gateway_enabled"]), "sourceFormat": row["source_format"], "nodeCount": row["node_count"],
            "rawNodeCount": len(raw_nodes), "nodePreview": [item.get("name") for item in nodes[:8]],
            "filter": filter_config, "filterSource": row["filter_source"], "filterPreview": filter_preview,
            "aiAnalysis": {
                key: ai_analysis.get(key)
                for key in ("reason", "confidence", "provider", "model", "analyzedAt")
                if ai_analysis.get(key) is not None
            },
            "usage": usage, "fetchedAt": row["fetched_at"],
            "urlRepeatable": bool(row["url_repeatable"]), "consumedAt": row["consumed_at"],
            "nextRefreshAt": row["next_refresh_at"], "lastError": row["last_error"], "updatedAt": row["updated_at"],
            "deliveryPaths": {
                "clash": f"/sub/{row['delivery_token']}/clash.yaml",
                "surge": f"/sub/{row['delivery_token']}/surge.conf",
            },
        }

    def list(self, user: dict[str, Any]) -> dict[str, Any]:
        with _db() as connection:
            if user["role"] == "admin":
                rows = connection.execute("SELECT subscriptions.*, users.username owner_name FROM subscriptions JOIN users ON users.id = subscriptions.owner_id ORDER BY gateway_enabled DESC, created_at").fetchall()
            else:
                rows = connection.execute("SELECT subscriptions.*, users.username owner_name FROM subscriptions JOIN users ON users.id = subscriptions.owner_id WHERE owner_id = ? ORDER BY created_at", (user["id"],)).fetchall()
        items = [self._public(row) for row in rows]
        gateway_items = [item for item in items if item["gatewayEnabled"]]
        if len(gateway_items) >= 2:
            gateway_name: str | None = f"混合池 · {len(gateway_items)} 个订阅"
        elif len(gateway_items) == 1:
            gateway_name = str(gateway_items[0]["name"])
        else:
            gateway_name = None
            active_combo = combos.gateway_combo()
            if active_combo is not None:
                gateway_name = f"组合 · {active_combo['name']}"
        return {
            "subscriptions": items,
            "summary": {
                "count": len(items),
                "nodes": sum(item["nodeCount"] for item in items),
                "healthy": sum(not item["lastError"] and bool(item["fetchedAt"]) for item in items),
                "gateway": gateway_name,
                "gatewayCount": len(gateway_items),
                "gatewayIds": [str(item["id"]) for item in gateway_items],
            },
        }

    def get(self, subscription_id: str, user: dict[str, Any]) -> dict[str, Any]:
        return self._public(self._authorize(self._row(subscription_id), user))

    def create(self, user: dict[str, Any], name: str, url: str, interval: int, enabled: bool, url_repeatable: bool = False) -> str:
        subscription_id = secrets.token_hex(10)
        now = int(time.time())
        with _db() as connection:
            count = int(connection.execute("SELECT COUNT(*) FROM subscriptions WHERE owner_id = ?", (user["id"],)).fetchone()[0])
            if count >= MAX_SUBSCRIPTIONS_PER_USER:
                raise ValueError(f"每个用户最多可创建 {MAX_SUBSCRIPTIONS_PER_USER} 个订阅")
            connection.execute(
                "INSERT INTO subscriptions(id,owner_id,name,url,interval_seconds,enabled,gateway_enabled,url_repeatable,delivery_token,next_refresh_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
                (subscription_id, user["id"], name.strip(), url.strip(), interval, int(enabled), 0, int(bool(url_repeatable)), secrets.token_urlsafe(24), now, now, now),
            )
        return subscription_id

    def update(self, subscription_id: str, user: dict[str, Any], updates: dict[str, Any]) -> None:
        row = self._authorize(self._row(subscription_id), user)
        mapping = {"name": "name", "url": "url", "interval": "interval_seconds", "enabled": "enabled", "urlRepeatable": "url_repeatable"}
        assignments: list[str] = []
        values: list[Any] = []
        for key, column in mapping.items():
            if key not in updates:
                continue
            value = updates[key]
            if key in {"name", "url"}:
                value = value.strip()
            if key in {"enabled", "urlRepeatable"}:
                value = int(bool(value))
            assignments.append(f"{column} = ?")
            values.append(value)
        if "url" in updates:
            assignments.extend(("next_refresh_at = ?", "last_error = NULL"))
            values.append(int(time.time()))
        if not assignments:
            return
        assignments.append("updated_at = ?")
        values.extend((int(time.time()), subscription_id))
        with _db() as connection:
            connection.execute(f"UPDATE subscriptions SET {', '.join(assignments)} WHERE id = ?", values)

    def delete(self, subscription_id: str, user: dict[str, Any]) -> bool:
        row = self._authorize(self._row(subscription_id), user)
        with _db() as connection:
            connection.execute("DELETE FROM subscriptions WHERE id = ?", (subscription_id,))
        return bool(row["gateway_enabled"])

    def rotate_token(self, subscription_id: str, user: dict[str, Any]) -> dict[str, Any]:
        self._authorize(self._row(subscription_id), user)
        with _db() as connection:
            connection.execute(
                "UPDATE subscriptions SET delivery_token = ?, updated_at = ? WHERE id = ?",
                (secrets.token_urlsafe(24), int(time.time()), subscription_id),
            )
        return self.get(subscription_id, user)

    def activate(self, subscription_id: str) -> None:
        """Enable subscription_id in the gateway pool additively without disabling other active subscriptions."""
        row = self._row(subscription_id)
        if row is None:
            raise KeyError(subscription_id)
        if not row["payload_json"]:
            raise ValueError("请先成功刷新订阅，再设为网关节点源")
        with _db() as connection:
            connection.execute("UPDATE rotation_combos SET gateway_enabled = 0")
            connection.execute(
                "UPDATE subscriptions SET gateway_enabled = 1, enabled = 1, updated_at = ? WHERE id = ?",
                (int(time.time()), subscription_id),
            )

    def set_gateway_ids(self, subscription_ids: list[str]) -> None:
        """Atomically set the exact list of active gateway subscriptions."""
        unique_ids = list(dict.fromkeys(str(sid).strip() for sid in subscription_ids if str(sid).strip()))
        now = int(time.time())
        with _db() as connection:
            connection.execute("UPDATE rotation_combos SET gateway_enabled = 0")
            connection.execute("UPDATE subscriptions SET gateway_enabled = 0, updated_at = ?", (now,))
            if unique_ids:
                placeholders = ",".join("?" for _ in unique_ids)
                connection.execute(
                    f"UPDATE subscriptions SET gateway_enabled = 1, enabled = 1, updated_at = ? WHERE id IN ({placeholders})",
                    [now, *unique_ids],
                )

    def gateway_ids(self) -> list[str]:
        with _db() as connection:
            rows = connection.execute(
                "SELECT id FROM subscriptions WHERE gateway_enabled = 1 ORDER BY created_at"
            ).fetchall()
        return [str(row["id"]) for row in rows]

    def gateway_id(self) -> str | None:
        ids = self.gateway_ids()
        return ids[0] if ids else None

    def resolve_gateway_nodes(self) -> tuple[list[dict[str, Any]], dict[str, list[str]], list[sqlite3.Row]]:
        with _db() as connection:
            rows = connection.execute(
                "SELECT id, name, payload_json, node_count FROM subscriptions WHERE gateway_enabled = 1 ORDER BY created_at"
            ).fetchall()
        sources: list[tuple[str, str, list[dict[str, Any]]]] = []
        valid_rows: list[sqlite3.Row] = []
        for row in rows:
            if not row["payload_json"]:
                continue
            try:
                nodes = json.loads(row["payload_json"])
            except (TypeError, ValueError):
                continue
            clean = [node for node in nodes if isinstance(node, dict) and str(node.get("name") or "").strip()]
            if not clean:
                continue
            sources.append((str(row["id"]), str(row["name"] or row["id"][:6]).strip(), clean))
            valid_rows.append(row)
        if not sources:
            return [], {}, []
        merged, by_sub = _merge_subscription_node_sources(
            sources,
            prefix_mode="provider",
            single_passthrough=True,
        )
        return merged, by_sub, valid_rows

    def _get_or_create_gateway_pool_token(self, *, rotate: bool = False) -> str:
        key = "gateway_pool_delivery_token"
        now = int(time.time())
        with _db() as connection:
            if not rotate:
                row = connection.execute("SELECT value FROM app_settings WHERE key = ?", (key,)).fetchone()
                if row and str(row["value"]).strip():
                    return str(row["value"]).strip()
            token = secrets.token_urlsafe(24)
            connection.execute(
                """
                INSERT INTO app_settings(key, value, updated_at) VALUES(?, ?, ?)
                ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
                """,
                (key, token, now),
            )
            return token

    def gateway_pool_summary(self) -> dict[str, Any]:
        resolved_nodes, _, valid_rows = self.resolve_gateway_nodes()
        token = self._get_or_create_gateway_pool_token()
        members = [
            {
                "id": str(row["id"]),
                "name": str(row["name"]),
                "nodeCount": int(row["node_count"] or 0),
            }
            for row in valid_rows
        ]
        regions = _delivery_regions(resolved_nodes) if resolved_nodes else []
        countries = [
            {"country": region, "flag": REGION_EMOJIS.get(region, "🌐"), "count": len(names)}
            for region, names in regions
        ]
        return {
            "active": len(valid_rows) > 0,
            "multi": len(valid_rows) >= 2,
            "subscriptionIds": [str(row["id"]) for row in valid_rows],
            "members": members,
            "nodeCount": len(resolved_nodes),
            "countries": countries,
            "deliveryPaths": {
                "clash": f"/sub/gateway/{token}/clash.yaml",
                "surge": f"/sub/gateway/{token}/surge.conf",
            },
        }

    def rotate_gateway_pool_token(self) -> dict[str, Any]:
        self._get_or_create_gateway_pool_token(rotate=True)
        return self.gateway_pool_summary()

    def gateway_pool_delivery(self, token: str, client: str, managed_url: str | None = None) -> str:
        with _db() as connection:
            row = connection.execute(
                "SELECT value FROM app_settings WHERE key = 'gateway_pool_delivery_token'"
            ).fetchone()
        stored_token = str(row["value"]).strip() if row else ""
        if not stored_token or not hmac.compare_digest(stored_token, str(token or "").strip()):
            raise KeyError(token)
        nodes, _, _ = self.resolve_gateway_nodes()
        if not nodes:
            raise ValueError("当前网关节点池为空，请先开启至少一个订阅")
        if client == "clash":
            return _clash_delivery("Egresscope 网关节点池", nodes)
        if client == "surge":
            return _surge_delivery("Egresscope 网关节点池", nodes, managed_url)
        raise KeyError(client)

    def deactivate(self, subscription_id: str) -> None:
        with _db() as connection:
            result = connection.execute("UPDATE subscriptions SET gateway_enabled = 0, updated_at = ? WHERE id = ?", (int(time.time()), subscription_id))
        if result.rowcount != 1:
            raise KeyError(subscription_id)

    async def refresh(self, subscription_id: str, user: dict[str, Any] | None = None) -> dict[str, Any]:
        row = self._row(subscription_id)
        if user is not None:
            row = self._authorize(row, user)
        if row is None:
            raise KeyError(subscription_id)
        try:
            async with SUBSCRIPTION_REFRESH_SEMAPHORE:
                sub_url = str(row["url"])
                g94_raw = await asyncio.to_thread(g94_store.get_raw)
                is_g94 = is_g94_subscription_url(sub_url, g94_raw["apiBaseUrl"])
                ua = G94_SUBSCRIPTION_USER_AGENT if is_g94 else subscription_user_agent(sub_url, g94_raw["apiBaseUrl"])
                content, usage = await _download_subscription(sub_url, user_agent=ua)
                source_format, raw_nodes = _parse_subscription(content)
                resolved_mantle: list[dict[str, Any]] = []
                if is_g94 and bool(g94_raw.get("enabled")):
                    mantle_nodes = await _download_g94_mantle_nodes(sub_url)
                    if mantle_nodes:
                        raw_nodes, resolved_mantle = merge_g94_mantle_nodes(raw_nodes, mantle_nodes)
                filter_config = normalize_filter(json.loads(row["filter_json"] or "{}"))
                nodes, _ = apply_node_filter(raw_nodes, filter_config)
                now = int(time.time())
                with _db() as connection:
                    connection.execute(
                        "UPDATE subscriptions SET source_format=?,node_count=?,raw_payload_json=?,payload_json=?,usage_json=?,fetched_at=?,next_refresh_at=?,consumed_at=?,last_error=NULL,updated_at=? WHERE id=?",
                        (
                            source_format,
                            len(nodes),
                            json.dumps(raw_nodes, ensure_ascii=False, separators=(",", ":")),
                            json.dumps(nodes, ensure_ascii=False, separators=(",", ":")),
                            json.dumps(usage, separators=(",", ":")),
                            now,
                            now + int(row["interval_seconds"]),
                            now,
                            now,
                            subscription_id,
                        ),
                    )
                if resolved_mantle:
                    await asyncio.to_thread(
                        g94_store.save,
                        subscription_id=subscription_id,
                        subscription_url=sub_url,
                        mantle_nodes=resolved_mantle,
                        last_sync_at=now,
                    )
                    try:
                        await g94_supervisor.sync()
                    except Exception:
                        logger.warning("g94 supervisor sync after subscription refresh failed", exc_info=True)
            _record_gateway_event(
                "info", "subscription", f"订阅「{row['name']}」已刷新",
                f"解析到 {len(nodes)} 个节点",
                {"subscriptionId": subscription_id, "nodeCount": len(nodes)},
                event_key=f"sub:{subscription_id}:refresh:{int(time.time()) // 3600}",
            )
        except Exception as exc:
            now = int(time.time())
            message = _sanitized_subscription_error(exc, str(row["url"]))
            with _db() as connection:
                connection.execute("UPDATE subscriptions SET last_error=?,next_refresh_at=?,updated_at=? WHERE id=?", (message, now + min(900, int(row["interval_seconds"])), now, subscription_id))
            _record_gateway_event(
                "warning", "subscription", f"订阅「{row['name']}」刷新失败",
                message, {"subscriptionId": subscription_id},
                event_key=f"sub:{subscription_id}:refresh-fail:{int(time.time()) // 3600}",
            )
            raise ValueError(message) from None
        refreshed = self._row(subscription_id)
        assert refreshed is not None
        return self._public(refreshed)

    def filter_workspace(self, subscription_id: str, user: dict[str, Any]) -> dict[str, Any]:
        row = self._authorize(self._row(subscription_id), user)
        raw_nodes = json.loads(row["raw_payload_json"] or row["payload_json"] or "[]")
        filter_config = normalize_filter(json.loads(row["filter_json"] or "{}"))
        _, preview = apply_node_filter(raw_nodes, filter_config, allow_empty=True)
        return {
            "subscription": self._public(row),
            "filter": filter_config,
            "preview": preview,
        }

    def preview_filter(
        self,
        subscription_id: str,
        user: dict[str, Any],
        filter_config: dict[str, Any],
    ) -> dict[str, Any]:
        row = self._authorize(self._row(subscription_id), user)
        raw_nodes = json.loads(row["raw_payload_json"] or row["payload_json"] or "[]")
        if not raw_nodes:
            raise ValueError("请先成功刷新订阅，再预览节点过滤")
        normalized = normalize_filter(filter_config)
        _, preview = apply_node_filter(raw_nodes, normalized, allow_empty=True)
        return {"filter": normalized, "preview": preview}

    def update_filter(
        self,
        subscription_id: str,
        user: dict[str, Any],
        filter_config: dict[str, Any],
        source: str = "manual",
    ) -> dict[str, Any]:
        row = self._authorize(self._row(subscription_id), user)
        raw_nodes = json.loads(row["raw_payload_json"] or row["payload_json"] or "[]")
        if not raw_nodes:
            raise ValueError("请先成功刷新订阅，再配置节点过滤")
        normalized = normalize_filter(filter_config)
        nodes, preview = apply_node_filter(raw_nodes, normalized)
        now = int(time.time())
        with _db() as connection:
            connection.execute(
                """
                UPDATE subscriptions
                SET filter_json=?,filter_source=?,filter_updated_at=?,payload_json=?,node_count=?,updated_at=?
                WHERE id=?
                """,
                (
                    json.dumps(normalized, ensure_ascii=False, separators=(",", ":")),
                    source if source in {"manual", "ai"} else "manual",
                    now,
                    json.dumps(nodes, ensure_ascii=False, separators=(",", ":")),
                    len(nodes),
                    now,
                    subscription_id,
                ),
            )
        result = self.get(subscription_id, user)
        result["filterPreview"] = preview
        return result

    def ai_inventory(self, subscription_id: str, user: dict[str, Any]) -> tuple[sqlite3.Row, list[dict[str, Any]], dict[str, Any]]:
        row = self._authorize(self._row(subscription_id), user)
        raw_nodes = json.loads(row["raw_payload_json"] or row["payload_json"] or "[]")
        if not raw_nodes:
            raise ValueError("请先成功刷新订阅，再让 AI 分析节点")
        filter_config = normalize_filter(json.loads(row["filter_json"] or "{}"))
        return row, raw_nodes, filter_config

    def save_ai_analysis(self, subscription_id: str, analysis: dict[str, Any]) -> None:
        with _db() as connection:
            result = connection.execute(
                "UPDATE subscriptions SET ai_analysis_json=?,updated_at=? WHERE id=?",
                (json.dumps(analysis, ensure_ascii=False, separators=(",", ":")), int(time.time()), subscription_id),
            )
        if result.rowcount != 1:
            raise KeyError(subscription_id)

    def due(self) -> list[str]:
        with _db() as connection:
            rows = connection.execute(
                "SELECT id FROM subscriptions WHERE enabled = 1 AND url_repeatable = 1 AND next_refresh_at <= ? ORDER BY next_refresh_at LIMIT 8",
                (int(time.time()),),
            ).fetchall()
        return [str(row["id"]) for row in rows]

    def delivery(self, token: str, client: str, managed_url: str | None = None) -> str:
        with _db() as connection:
            row = connection.execute("SELECT name,payload_json FROM subscriptions WHERE delivery_token = ? AND enabled = 1", (token,)).fetchone()
        if not row or not row["payload_json"]:
            raise KeyError(token)
        nodes = json.loads(row["payload_json"])
        if client == "clash":
            return _clash_delivery(str(row["name"]), nodes)
        if client == "surge":
            return _surge_delivery(str(row["name"]), nodes, managed_url)
        raise KeyError(client)

    def overlay_config(self, config: dict[str, Any]) -> dict[str, Any]:
        g94_raw = g94_store.get_raw()
        has_g94 = bool(g94_raw["enabled"] and g94_raw["mantleNodes"])
        nodes, _, _ = self.resolve_gateway_nodes()
        if not nodes:
            active_combo = combos.gateway_combo()
            if active_combo is None:
                return config
            nodes, _ = combos.resolve_nodes(str(active_combo["id"]))
            if not nodes:
                return config
        config = _overlay_subscription_nodes(config, nodes)
        if has_g94:
            config = inject_g94_direct_rules(
                config,
                api_base_url=g94_raw["apiBaseUrl"],
                gateway_url=g94_raw["gatewayUrl"],
                mantle_nodes=g94_raw["mantleNodes"],
            )
        return config


_LEADING_FLAG_RE = re.compile(r"^([\U0001F1E6-\U0001F1FF]{2})\s*")
_CONTROL_CHAR_RE = re.compile(r"[\x00-\x1f\x7f]")


def _sanitize_combo_node_name(value: str) -> str:
    cleaned = _CONTROL_CHAR_RE.sub(" ", value).strip()
    if len(cleaned) > MAX_NODE_NAME_LENGTH:
        cleaned = cleaned[:MAX_NODE_NAME_LENGTH].rstrip()
    return cleaned or "Node"


def _format_prefixed_node_name(provider: str, original: str) -> str:
    stripped = original.lstrip()
    match = _LEADING_FLAG_RE.match(stripped)
    if match:
        flag = match.group(1)
        rest = stripped[match.end():].strip()
        if rest:
            return _sanitize_combo_node_name(f"{flag} [{provider}] {rest}")
        return _sanitize_combo_node_name(f"{flag} [{provider}]")
    return _sanitize_combo_node_name(f"[{provider}] {stripped}")


def _merge_subscription_node_sources(
    sources: list[tuple[str, str, list[dict[str, Any]]]],
    *,
    prefix_mode: str = "provider",
    single_passthrough: bool = True,
    reserved_names: set[str] | None = None,
) -> tuple[list[dict[str, Any]], dict[str, list[str]]]:
    """Merge node lists from (sub_id, provider_name, nodes) tuples.

    When single_passthrough is True and only one source is supplied, original node names
    are preserved verbatim. For multiple sources, duplicate provider names are
    disambiguated, flag-preserving `[Provider]` prefixes are applied (or only on
    collisions when prefix_mode == "auto"), and colliding names receive ` #2` suffixes.
    """
    if not sources:
        return [], {}
    if single_passthrough and len(sources) == 1:
        sid, _, raw_nodes = sources[0]
        resolved: list[dict[str, Any]] = []
        names: list[str] = []
        for item in raw_nodes:
            if not isinstance(item, dict):
                continue
            name = str(item.get("name") or "").strip()
            if not name:
                continue
            clean = {k: v for k, v in item.items() if not str(k).startswith("_")}
            resolved.append(clean)
            names.append(name)
        return resolved, {sid: names}

    raw_provider_names: dict[str, str] = {}
    sub_order: list[str] = []
    for sid, provider_name, _ in sources:
        if sid not in raw_provider_names:
            sub_order.append(sid)
            raw_provider_names[sid] = str(provider_name or sid[:6]).strip() or sid[:6]
    name_counts: dict[str, int] = defaultdict(int)
    for name in raw_provider_names.values():
        name_counts[name] += 1
    provider_labels = {
        sid: (raw_provider_names[sid] if name_counts[raw_provider_names[sid]] == 1 else f"{raw_provider_names[sid]}·{sid[:6]}")
        for sid in sub_order
    }

    reserved = set(reserved_names or ())
    reserved.update({
        DELIVERY_MAIN_POLICY,
        DELIVERY_MANUAL_POLICY,
        DELIVERY_DIRECT_POLICY,
        DELIVERY_REJECT_POLICY,
        DELIVERY_CLEAN_POLICY,
        DELIVERY_FINAL_POLICY,
    })
    reserved.update(DELIVERY_SERVICE_POLICIES)

    raw_name_totals: dict[str, int] = defaultdict(int)
    for _, _, raw_nodes in sources:
        for item in raw_nodes:
            if isinstance(item, dict) and str(item.get("name") or "").strip():
                raw_name_totals[str(item["name"]).strip()] += 1

    used_names: set[str] = set(reserved)
    resolved = []
    by_sub: dict[str, list[str]] = defaultdict(list)

    for sid, _, raw_nodes in sources:
        provider = provider_labels[sid]
        for item in raw_nodes:
            if not isinstance(item, dict):
                continue
            orig_raw = str(item.get("name") or "").strip()
            if not orig_raw:
                continue
            orig_name = _sanitize_combo_node_name(orig_raw)
            if prefix_mode == "provider":
                candidate = _format_prefixed_node_name(provider, orig_name)
            else:
                if raw_name_totals[orig_name] > 1 or orig_name in reserved:
                    candidate = _format_prefixed_node_name(provider, orig_name)
                else:
                    candidate = orig_name
            final_name = candidate
            suffix = 2
            while final_name in used_names:
                tail = f" #{suffix}"
                base = candidate[: max(1, MAX_NODE_NAME_LENGTH - len(tail))].rstrip()
                final_name = f"{base}{tail}"
                suffix += 1
            used_names.add(final_name)
            clean_node = {k: v for k, v in item.items() if not str(k).startswith("_")}
            clean_node["name"] = final_name
            resolved.append(clean_node)
            by_sub[sid].append(final_name)

    return resolved, dict(by_sub)


class ComboStore:
    """Composite subscription store merging multiple subscriptions into one unified node pool."""

    def __init__(self, database: Any = None) -> None:
        self._database = database or _db

    def _row(self, combo_id: str) -> sqlite3.Row | None:
        with self._database() as connection:
            return connection.execute(
                """
                SELECT rotation_combos.*, COALESCE(users.username, '') AS owner_name
                FROM rotation_combos
                LEFT JOIN users ON users.id = rotation_combos.owner_id
                WHERE rotation_combos.id = ?
                """,
                (combo_id,),
            ).fetchone()

    @staticmethod
    def _authorize(row: sqlite3.Row | None, user: dict[str, Any]) -> sqlite3.Row:
        if row is None:
            raise KeyError("combo")
        if user["role"] != "admin" and int(row["owner_id"]) != int(user["id"]):
            raise KeyError("combo")
        return row

    @staticmethod
    def _parse_state(raw: str | None) -> dict[str, Any]:
        try:
            parsed = json.loads(raw or "{}")
            return parsed if isinstance(parsed, dict) else {}
        except (TypeError, ValueError):
            return {}

    @staticmethod
    def _parse_sub_ids(raw: str | None) -> list[str]:
        try:
            parsed = json.loads(raw or "[]")
            if not isinstance(parsed, list):
                return []
            return list(dict.fromkeys(str(item).strip() for item in parsed if str(item).strip()))
        except (TypeError, ValueError):
            return []

    def _validate_member_subscriptions(self, user: dict[str, Any], subscription_ids: list[str]) -> list[str]:
        unique_ids = list(dict.fromkeys(str(item).strip() for item in subscription_ids if str(item).strip()))
        if not unique_ids:
            raise ValueError("组合至少需要选择一个订阅")
        placeholders = ",".join("?" for _ in unique_ids)
        with self._database() as connection:
            rows = connection.execute(
                f"SELECT id, owner_id FROM subscriptions WHERE id IN ({placeholders})",
                unique_ids,
            ).fetchall()
        by_id = {str(row["id"]): int(row["owner_id"]) for row in rows}
        for sub_id in unique_ids:
            if sub_id not in by_id:
                raise ValueError(f"订阅不存在：{sub_id}")
            if user["role"] != "admin" and by_id[sub_id] != int(user["id"]):
                raise ValueError("不能将其他用户的订阅加入个人组合")
        return unique_ids

    def _ensure_delivery_token(self, row: sqlite3.Row) -> str:
        token = str(row["delivery_token"] or "").strip()
        if token:
            return token
        token = secrets.token_urlsafe(24)
        with self._database() as connection:
            connection.execute(
                "UPDATE rotation_combos SET delivery_token = ?, updated_at = ? WHERE id = ?",
                (token, int(time.time()), str(row["id"])),
            )
        return token

    def pool(self, combo_id: str) -> list[dict[str, Any]]:
        row = self._row(combo_id)
        if row is None:
            raise KeyError(combo_id)
        owner_id = int(row["owner_id"] or 0)
        sub_ids = self._parse_sub_ids(row["subscription_ids"])
        if not sub_ids:
            return []
        merged: list[dict[str, Any]] = []
        with self._database() as connection:
            for sub_id in sub_ids:
                if owner_id == 0:
                    sub = connection.execute(
                        "SELECT id, name, payload_json FROM subscriptions WHERE id = ?",
                        (sub_id,),
                    ).fetchone()
                else:
                    sub = connection.execute(
                        "SELECT id, name, payload_json FROM subscriptions WHERE id = ? AND owner_id = ?",
                        (sub_id, owner_id),
                    ).fetchone()
                if not sub or not sub["payload_json"]:
                    continue
                try:
                    nodes = json.loads(sub["payload_json"])
                except (TypeError, ValueError):
                    continue
                sub_name = str(sub["name"] or sub_id[:6]).strip()
                for idx, node in enumerate(nodes):
                    if not isinstance(node, dict):
                        continue
                    name = str(node.get("name") or "").strip()
                    if not name:
                        continue
                    merged.append(
                        {
                            **node,
                            "_subscriptionId": sub_id,
                            "_providerName": sub_name,
                            "_nodeKey": f"{sub_id}::{idx}::{name}",
                        }
                    )
        return merged

    def resolve_nodes(
        self,
        combo_id: str,
        *,
        reserved_names: set[str] | None = None,
    ) -> tuple[list[dict[str, Any]], dict[str, list[str]]]:
        row = self._row(combo_id)
        if row is None:
            raise KeyError(combo_id)
        state = self._parse_state(row["state_json"])
        prefix_mode = str(state.get("prefixMode") or "provider")
        if prefix_mode not in {"provider", "auto"}:
            prefix_mode = "provider"
        pool_nodes = self.pool(combo_id)
        if not pool_nodes:
            return [], {}

        sources_map: dict[str, tuple[str, list[dict[str, Any]]]] = {}
        order: list[str] = []
        for item in pool_nodes:
            sid = str(item["_subscriptionId"])
            if sid not in sources_map:
                order.append(sid)
                sources_map[sid] = (str(item["_providerName"] or sid[:6]), [])
            sources_map[sid][1].append(item)
        sources = [(sid, sources_map[sid][0], sources_map[sid][1]) for sid in order]
        return _merge_subscription_node_sources(
            sources,
            prefix_mode=prefix_mode,
            single_passthrough=False,
            reserved_names=reserved_names,
        )

    def pool_summary(self, combo_id: str) -> dict[str, Any]:
        row = self._row(combo_id)
        if row is None:
            raise KeyError(combo_id)
        owner_id = int(row["owner_id"] or 0)
        sub_ids = self._parse_sub_ids(row["subscription_ids"])
        members: list[dict[str, Any]] = []
        with self._database() as connection:
            for sub_id in sub_ids:
                if owner_id == 0:
                    sub = connection.execute(
                        "SELECT id, name, node_count, last_error, fetched_at FROM subscriptions WHERE id = ?",
                        (sub_id,),
                    ).fetchone()
                else:
                    sub = connection.execute(
                        "SELECT id, name, node_count, last_error, fetched_at FROM subscriptions WHERE id = ? AND owner_id = ?",
                        (sub_id, owner_id),
                    ).fetchone()
                if sub is None:
                    members.append({"id": sub_id, "name": sub_id[:8], "nodeCount": 0, "missing": True, "lastError": "订阅已删除"})
                else:
                    members.append(
                        {
                            "id": str(sub["id"]),
                            "name": str(sub["name"]),
                            "nodeCount": int(sub["node_count"] or 0),
                            "missing": False,
                            "lastError": sub["last_error"],
                            "fetchedAt": sub["fetched_at"],
                        }
                    )
        resolved_nodes, _ = self.resolve_nodes(combo_id)
        regions = _delivery_regions(resolved_nodes)
        countries = [
            {"country": region, "flag": REGION_EMOJIS.get(region, "🌐"), "count": len(names)}
            for region, names in regions
        ]
        return {
            "nodeCount": len(resolved_nodes),
            "subscriptionCount": sum(1 for m in members if not m["missing"]),
            "countries": countries,
            "members": members,
        }

    def _public(self, row: sqlite3.Row) -> dict[str, Any]:
        combo_id = str(row["id"])
        state = self._parse_state(row["state_json"])
        prefix_mode = str(state.get("prefixMode") or "provider")
        if prefix_mode not in {"provider", "auto"}:
            prefix_mode = "provider"
        token = self._ensure_delivery_token(row)
        sub_ids = self._parse_sub_ids(row["subscription_ids"])
        pool_info = self.pool_summary(combo_id)
        return {
            "id": combo_id,
            "ownerId": int(row["owner_id"] or 0),
            "owner": str(row["owner_name"] or ""),
            "name": str(row["name"]),
            "subscriptionIds": sub_ids,
            "prefixMode": prefix_mode,
            "enabled": bool(row["enabled"]),
            "gatewayEnabled": bool(row["gateway_enabled"]),
            "lastError": str(row["last_error"] or "") or None,
            "pool": pool_info,
            "createdAt": int(row["created_at"] or 0),
            "updatedAt": int(row["updated_at"] or 0),
            "deliveryPaths": {
                "clash": f"/sub/combo/{token}/clash.yaml",
                "surge": f"/sub/combo/{token}/surge.conf",
            },
        }

    def list(self, user: dict[str, Any]) -> list[dict[str, Any]]:
        with self._database() as connection:
            if user["role"] == "admin":
                rows = connection.execute(
                    """
                    SELECT rotation_combos.*, COALESCE(users.username, '') AS owner_name
                    FROM rotation_combos
                    LEFT JOIN users ON users.id = rotation_combos.owner_id
                    ORDER BY rotation_combos.gateway_enabled DESC, rotation_combos.created_at
                    """
                ).fetchall()
            else:
                rows = connection.execute(
                    """
                    SELECT rotation_combos.*, COALESCE(users.username, '') AS owner_name
                    FROM rotation_combos
                    LEFT JOIN users ON users.id = rotation_combos.owner_id
                    WHERE rotation_combos.owner_id = ?
                    ORDER BY rotation_combos.created_at
                    """,
                    (user["id"],),
                ).fetchall()
        return [self._public(row) for row in rows]

    def get(self, combo_id: str, user: dict[str, Any]) -> dict[str, Any]:
        return self._public(self._authorize(self._row(combo_id), user))

    def create(self, user: dict[str, Any], name: str, subscription_ids: list[str], prefix_mode: str = "provider") -> dict[str, Any]:
        valid_ids = self._validate_member_subscriptions(user, subscription_ids)
        combo_id = secrets.token_hex(8)
        now = int(time.time())
        owner_id = 0 if user["role"] == "admin" else int(user["id"])
        # Keep owner_id = 0 when admin creates a cross-user combo, or admin's id if all belong to admin
        if user["role"] == "admin":
            with self._database() as connection:
                placeholders = ",".join("?" for _ in valid_ids)
                owners = {
                    int(r["owner_id"])
                    for r in connection.execute(
                        f"SELECT owner_id FROM subscriptions WHERE id IN ({placeholders})",
                        valid_ids,
                    ).fetchall()
                }
            owner_id = int(user["id"]) if owners == {int(user["id"])} else 0
        state = {"prefixMode": prefix_mode if prefix_mode in {"provider", "auto"} else "provider"}
        token = secrets.token_urlsafe(24)
        with self._database() as connection:
            connection.execute(
                """
                INSERT INTO rotation_combos(
                    id, name, subscription_ids, strategy, rotate_interval_seconds,
                    cross_region_interval_seconds, enabled, gateway_enabled,
                    rotation_prefs, state_json, last_error, owner_id, delivery_token,
                    created_at, updated_at
                ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
                """,
                (
                    combo_id,
                    name.strip(),
                    json.dumps(valid_ids, separators=(",", ":")),
                    "smart",
                    0,
                    0,
                    1,
                    0,
                    "[]",
                    json.dumps(state, separators=(",", ":")),
                    "",
                    owner_id,
                    token,
                    now,
                    now,
                ),
            )
        return self.get(combo_id, user)

    def update(self, combo_id: str, user: dict[str, Any], updates: dict[str, Any]) -> dict[str, Any]:
        row = self._authorize(self._row(combo_id), user)
        assignments: list[str] = []
        values: list[Any] = []
        if "name" in updates and updates["name"] is not None:
            assignments.append("name = ?")
            values.append(str(updates["name"]).strip())
        if "subscriptionIds" in updates and updates["subscriptionIds"] is not None:
            valid_ids = self._validate_member_subscriptions(user, list(updates["subscriptionIds"]))
            assignments.append("subscription_ids = ?")
            values.append(json.dumps(valid_ids, separators=(",", ":")))
            if user["role"] == "admin":
                with self._database() as connection:
                    placeholders = ",".join("?" for _ in valid_ids)
                    owners = {
                        int(r["owner_id"])
                        for r in connection.execute(
                            f"SELECT owner_id FROM subscriptions WHERE id IN ({placeholders})",
                            valid_ids,
                        ).fetchall()
                    }
                if len(owners) > 1 or (owners and owners != {int(row["owner_id"] or 0)}):
                    assignments.append("owner_id = ?")
                    values.append(0)
        if "prefixMode" in updates and updates["prefixMode"] is not None:
            state = self._parse_state(row["state_json"])
            state["prefixMode"] = str(updates["prefixMode"])
            assignments.append("state_json = ?")
            values.append(json.dumps(state, separators=(",", ":")))
        if assignments:
            assignments.extend(("last_error = ''", "updated_at = ?"))
            values.extend((int(time.time()), combo_id))
            with self._database() as connection:
                connection.execute(f"UPDATE rotation_combos SET {', '.join(assignments)} WHERE id = ?", values)
        return self.get(combo_id, user)

    def delete(self, combo_id: str, user: dict[str, Any]) -> bool:
        row = self._authorize(self._row(combo_id), user)
        was_gateway = bool(row["gateway_enabled"])
        with self._database() as connection:
            connection.execute("DELETE FROM rotation_combos WHERE id = ?", (combo_id,))
        return was_gateway

    def rotate_token(self, combo_id: str, user: dict[str, Any]) -> dict[str, Any]:
        self._authorize(self._row(combo_id), user)
        with self._database() as connection:
            connection.execute(
                "UPDATE rotation_combos SET delivery_token = ?, updated_at = ? WHERE id = ?",
                (secrets.token_urlsafe(24), int(time.time()), combo_id),
            )
        return self.get(combo_id, user)

    def activate(self, combo_id: str) -> list[str]:
        """Sync this combo's member subscriptions into the unified gateway pool."""
        row = self._row(combo_id)
        if row is None:
            raise KeyError(combo_id)
        sub_ids = self._parse_sub_ids(row["subscription_ids"])
        nodes, _ = self.resolve_nodes(combo_id)
        if not nodes:
            raise ValueError("组合节点池为空，请先刷新成员订阅")
        now = int(time.time())
        with self._database() as connection:
            placeholders = ",".join("?" for _ in sub_ids)
            valid_rows = connection.execute(
                f"SELECT id FROM subscriptions WHERE id IN ({placeholders}) AND payload_json IS NOT NULL AND payload_json != ''",
                sub_ids,
            ).fetchall()
            valid_ids = [str(r["id"]) for r in valid_rows]
            if not valid_ids:
                raise ValueError("组合节点池为空，请先刷新成员订阅")
            connection.execute("UPDATE rotation_combos SET gateway_enabled = 0")
            connection.execute("UPDATE subscriptions SET gateway_enabled = 0, updated_at = ?", (now,))
            v_placeholders = ",".join("?" for _ in valid_ids)
            connection.execute(
                f"UPDATE subscriptions SET gateway_enabled = 1, enabled = 1, updated_at = ? WHERE id IN ({v_placeholders})",
                [now, *valid_ids],
            )
            connection.execute(
                "UPDATE rotation_combos SET last_error = '', updated_at = ? WHERE id = ?",
                (now, combo_id),
            )
        return valid_ids

    def deactivate(self, combo_id: str) -> None:
        with self._database() as connection:
            result = connection.execute(
                "UPDATE rotation_combos SET gateway_enabled = 0, updated_at = ? WHERE id = ?",
                (int(time.time()), combo_id),
            )
        if result.rowcount != 1:
            raise KeyError(combo_id)

    def gateway_combo(self) -> sqlite3.Row | None:
        with self._database() as connection:
            return connection.execute(
                "SELECT * FROM rotation_combos WHERE gateway_enabled = 1 LIMIT 1"
            ).fetchone()

    def gateway_id(self) -> str | None:
        row = self.gateway_combo()
        return str(row["id"]) if row else None

    def contains_in_gateway(self, subscription_id: str) -> bool:
        row = self.gateway_combo()
        if row is None:
            return False
        return str(subscription_id) in self._parse_sub_ids(row["subscription_ids"])

    def prune_subscription(self, subscription_id: str) -> bool:
        """Remove a deleted subscription from all combos. Returns True if active gateway combo changed."""
        target = str(subscription_id)
        affected_gateway = False
        now = int(time.time())
        with self._database() as connection:
            rows = connection.execute("SELECT id, subscription_ids, gateway_enabled FROM rotation_combos").fetchall()
            for row in rows:
                sub_ids = self._parse_sub_ids(row["subscription_ids"])
                if target not in sub_ids:
                    continue
                remaining = [sid for sid in sub_ids if sid != target]
                disable_gw = bool(row["gateway_enabled"]) and not remaining
                if row["gateway_enabled"]:
                    affected_gateway = True
                connection.execute(
                    "UPDATE rotation_combos SET subscription_ids = ?, gateway_enabled = ?, updated_at = ? WHERE id = ?",
                    (
                        json.dumps(remaining, separators=(",", ":")),
                        0 if disable_gw else int(row["gateway_enabled"]),
                        now,
                        str(row["id"]),
                    ),
                )
        if affected_gateway:
            active = self.gateway_combo()
            if active is not None:
                nodes, _ = self.resolve_nodes(str(active["id"]))
                if not nodes:
                    with self._database() as connection:
                        connection.execute(
                            "UPDATE rotation_combos SET gateway_enabled = 0, updated_at = ? WHERE id = ?",
                            (now, str(active["id"])),
                        )
        return affected_gateway

    def delivery(self, token: str, client: str, managed_url: str | None = None) -> str:
        with self._database() as connection:
            row = connection.execute(
                "SELECT id, name FROM rotation_combos WHERE delivery_token = ?",
                (token,),
            ).fetchone()
        if row is None:
            raise KeyError(token)
        nodes, _ = self.resolve_nodes(str(row["id"]))
        if not nodes:
            raise ValueError("组合节点池为空")
        if client == "clash":
            return _clash_delivery(str(row["name"]), nodes)
        if client == "surge":
            return _surge_delivery(str(row["name"]), nodes, managed_url)
        raise KeyError(client)


subscriptions = SubscriptionStore()
combos = ComboStore()
g94_store = G94Store(_db)
g94_supervisor = G94Supervisor(
    g94_store,
    settings.data_dir,
    settings.controller_url,
    settings.controller_secret,
)
ai_settings = AISettingsStore(_db)
subscription_ai = SubscriptionAIAnalyzer(ai_settings)
traffic_anomalies = TrafficAnomalyStore(_db)
traffic_anomaly_ai = TrafficAnomalyAnalyzer(ai_settings)
AI_ANALYSIS_SEMAPHORE = asyncio.Semaphore(2)
AI_ANALYSIS_LAST_RUN: dict[int, float] = {}
AI_ANALYSIS_RATE_LOCK = threading.Lock()


def _claim_ai_analysis(user_id: int) -> None:
    now = time.monotonic()
    with AI_ANALYSIS_RATE_LOCK:
        previous = AI_ANALYSIS_LAST_RUN.get(user_id, 0)
        if now - previous < 20:
            raise ValueError(f"AI 分析请求过于频繁，请在 {max(1, round(20 - (now - previous)))} 秒后重试")
        AI_ANALYSIS_LAST_RUN[user_id] = now


def _serialized_rule_operation(method: Any) -> Any:
    def wrapped(self: Any, *args: Any, **kwargs: Any) -> Any:
        with self.mutation_lock:
            return method(self, *args, **kwargs)

    return wrapped


class RuleWorkspace:
    """A persistent rule overlay compiled against the latest node configuration."""

    def __init__(self) -> None:
        self.path = settings.data_dir / "managed-rules.json"
        self.lock = asyncio.Lock()
        self.mutation_lock = threading.RLock()
        self.last_error: str | None = None

    def _base_config(self) -> dict[str, Any]:
        try:
            payload = yaml.safe_load(settings.config_path.read_text(encoding="utf-8")) or {}
        except PermissionError as exc:
            raise ValueError("面板只能只读访问 mihomo 配置，但当前文件权限不允许读取") from exc
        except (OSError, yaml.YAMLError) as exc:
            raise ValueError("无法读取 mihomo 基础配置") from exc
        if not isinstance(payload, dict):
            raise ValueError("mihomo 基础配置格式不正确")
        return subscriptions.overlay_config(payload)

    def _new_workspace(self) -> dict[str, Any]:
        config = self._base_config()
        try:
            defaults = json.loads(settings.default_rule_sets_path.read_text(encoding="utf-8"))
            rule_sets = defaults.get("ruleSets") or []
        except (OSError, json.JSONDecodeError) as exc:
            raise ValueError("无法读取内置规则集目录") from exc
        base_rules = [str(item) for item in (config.get("rules") or [])]
        fallback = [item for item in base_rules if _parsed_rule(item)["type"] in {"GEOIP", "MATCH"}][-2:]
        if not fallback or _parsed_rule(fallback[-1])["type"] != "MATCH":
            fallback = ["MATCH,DIRECT"]
        now = int(time.time())
        return {
            "version": 2,
            "revision": 1,
            "appliedRevision": 0,
            "createdAt": now,
            "updatedAt": now,
            "ruleSets": rule_sets,
            "customRules": [],
            "fallbackRules": fallback,
        }

    def _load(self, create: bool = True) -> dict[str, Any] | None:
        if not self.path.exists():
            if not create:
                return None
            workspace = self._new_workspace()
            self._save(workspace)
            return workspace
        try:
            payload = json.loads(self.path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            raise ValueError("规则工作区文件已损坏") from exc
        if not isinstance(payload, dict) or payload.get("version") != 2 or not isinstance(payload.get("ruleSets"), list):
            raise ValueError("规则工作区格式不正确")
        return payload

    def _save(self, workspace: dict[str, Any]) -> None:
        settings.data_dir.mkdir(parents=True, exist_ok=True)
        temporary = self.path.with_suffix(".json.tmp")
        temporary.write_text(json.dumps(workspace, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")
        os.chmod(temporary, 0o600)
        os.replace(temporary, self.path)

    def _save_rendered_config(self, payload: str) -> None:
        """Atomically persist the last explicitly applied mihomo config.

        The mihomo container starts from this file. A panel restart can then
        remain a control-plane-only event instead of forcing a live TUN/config
        reload that interrupts unrelated gateway traffic.
        """
        path = settings.managed_config_path
        path.parent.mkdir(parents=True, exist_ok=True)
        temporary = path.with_suffix(path.suffix + ".tmp")
        temporary.write_text(payload, encoding="utf-8")
        os.chmod(temporary, 0o600)
        os.replace(temporary, path)

    @staticmethod
    def _touch(workspace: dict[str, Any]) -> None:
        workspace["revision"] = int(workspace.get("revision") or 0) + 1
        workspace["updatedAt"] = int(time.time())

    @staticmethod
    def provider_id(rule_set_id: str) -> str:
        return "ssslab-" + hashlib.sha1(rule_set_id.encode()).hexdigest()[:12]

    def match_catalog(self) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        providers: dict[str, dict[str, Any]] = {}
        custom: dict[tuple[str, str], dict[str, Any]] = {}
        fallback: dict[tuple[str, str], dict[str, Any]] = {}
        for index, item in enumerate(workspace.get("ruleSets") or []):
            item_id = str(item.get("id") or "")
            providers[self.provider_id(item_id)] = {
                "label": str(item.get("name") or f"规则集 {index + 1}"),
                "source": "rule-set",
                "sourceId": item_id,
                "sourceLabel": "规则集",
                "detail": f"规则集 #{index + 1:02d}",
            }
        for index, item in enumerate(workspace.get("customRules") or []):
            if not item.get("enabled", True):
                continue
            parsed = _parsed_rule(str(item.get("content") or ""))
            key = (_canonical_rule_type(parsed["type"]), str(parsed["matcher"]).casefold())
            custom[key] = {
                "label": str(item.get("note") or f"自定义规则 {index + 1}"),
                "source": "custom",
                "sourceId": str(item.get("id") or ""),
                "sourceLabel": "自定义规则",
                "detail": str(item.get("content") or ""),
            }
        for index, content in enumerate(workspace.get("fallbackRules") or []):
            parsed = _parsed_rule(str(content))
            rule_type = _canonical_rule_type(parsed["type"])
            matcher = str(parsed["matcher"])
            if rule_type == "MATCH":
                label = "最终兜底"
            elif rule_type == "GEOIP" and matcher.casefold() == "cn":
                label = "国内 IP 兜底"
            else:
                label = f"安全兜底 {index + 1}"
            fallback[(rule_type, matcher.casefold())] = {
                "label": label,
                "source": "fallback",
                "sourceId": f"fallback-{index}",
                "sourceLabel": "安全兜底",
                "detail": str(content),
            }
        return {"providers": providers, "custom": custom, "fallback": fallback}

    def resolve_match(
        self,
        rule_type: str,
        rule_payload: str,
        catalog: dict[str, Any] | None = None,
        stored_label: str = "",
    ) -> dict[str, str]:
        catalog = catalog or self.match_catalog()
        raw_type = str(rule_type or "").strip()
        payload = str(rule_payload or "").strip()
        canonical = _canonical_rule_type(raw_type) if raw_type else ""
        match: dict[str, Any] | None = None
        if canonical == "RULE-SET":
            match = catalog["providers"].get(payload)
        if match is None and canonical:
            key = (canonical, payload.casefold())
            match = catalog["custom"].get(key) or catalog["fallback"].get(key)
        if match is not None:
            return {**match, "type": canonical, "payload": payload}
        if not canonical:
            return {
                "label": stored_label or payload or "未识别规则",
                "source": "legacy",
                "sourceId": "",
                "sourceLabel": "历史记录",
                "detail": "",
                "type": "",
                "payload": payload,
            }
        type_label = RULE_TYPE_LABELS.get(canonical, canonical)
        if canonical == "RULE-SET":
            label = "未识别规则集"
        elif canonical == "MATCH":
            label = "最终匹配"
        else:
            label = f"{type_label} · {payload}" if payload else type_label
        detail = ",".join(part for part in (canonical, payload) if part)
        return {
            "label": label,
            "source": "unmanaged",
            "sourceId": "",
            "sourceLabel": "未纳管规则",
            "detail": detail,
            "type": canonical,
            "payload": payload,
        }

    def summary(self) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        config = self._base_config()
        policies = [str(item.get("name")) for item in (config.get("proxy-groups") or []) if item.get("name")]
        custom = [{**rule, **_parsed_rule(str(rule.get("content") or "")), "index": index} for index, rule in enumerate(workspace.get("customRules") or [])]
        fallback = [{"content": content, **_parsed_rule(content)} for content in workspace.get("fallbackRules") or []]
        return {
            "revision": workspace.get("revision", 1),
            "appliedRevision": workspace.get("appliedRevision", 0),
            "dirty": workspace.get("revision", 1) != workspace.get("appliedRevision", 0),
            "updatedAt": workspace.get("updatedAt"),
            "lastError": self.last_error,
            "ruleSets": [{**item, "providerId": self.provider_id(str(item.get("id")))} for item in workspace.get("ruleSets") or []],
            "customRules": custom,
            "fallbackRules": fallback,
            "availablePolicies": policies,
            "counts": {
                "ruleSets": len(workspace.get("ruleSets") or []),
                "enabledRuleSets": sum(bool(item.get("enabled", True)) for item in workspace.get("ruleSets") or []),
                "customRules": len(custom),
            },
        }

    @_serialized_rule_operation
    def reset(self) -> dict[str, Any]:
        workspace = self._new_workspace()
        self._save(workspace)
        self.last_error = None
        return workspace

    @_serialized_rule_operation
    def add_rule_set(self, payload: dict[str, Any]) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        rule_set = {"id": secrets.token_hex(8), **payload}
        workspace["ruleSets"].append(rule_set)
        self._touch(workspace)
        self._save(workspace)
        return rule_set

    @_serialized_rule_operation
    def update_rule_set(self, rule_set_id: str, updates: dict[str, Any]) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        rule_set = next((item for item in workspace["ruleSets"] if item.get("id") == rule_set_id), None)
        if rule_set is None:
            raise KeyError(rule_set_id)
        rule_set.update(updates)
        self._touch(workspace)
        self._save(workspace)
        return rule_set

    @_serialized_rule_operation
    def delete_rule_set(self, rule_set_id: str) -> None:
        workspace = self._load()
        assert workspace is not None
        before = len(workspace["ruleSets"])
        workspace["ruleSets"] = [item for item in workspace["ruleSets"] if item.get("id") != rule_set_id]
        if len(workspace["ruleSets"]) == before:
            raise KeyError(rule_set_id)
        self._touch(workspace)
        self._save(workspace)

    @_serialized_rule_operation
    def move_rule_set(self, rule_set_id: str, direction: str) -> int:
        workspace = self._load()
        assert workspace is not None
        index = next((i for i, item in enumerate(workspace["ruleSets"]) if item.get("id") == rule_set_id), -1)
        if index < 0:
            raise KeyError(rule_set_id)
        target = index - 1 if direction == "up" else index + 1
        target = max(0, min(target, len(workspace["ruleSets"]) - 1))
        if target != index:
            workspace["ruleSets"][index], workspace["ruleSets"][target] = workspace["ruleSets"][target], workspace["ruleSets"][index]
            self._touch(workspace)
            self._save(workspace)
        return target

    @_serialized_rule_operation
    def reorder_rule_sets(self, ordered_ids: list[str]) -> list[str]:
        workspace = self._load()
        assert workspace is not None
        existing = workspace.get("ruleSets") or []
        by_id = {str(item.get("id")): item for item in existing}
        if len(ordered_ids) != len(existing) or set(ordered_ids) != set(by_id.keys()):
            raise ValueError("规则集排序列表与当前规则集不匹配")
        current_order = [str(item.get("id")) for item in existing]
        if ordered_ids != current_order:
            workspace["ruleSets"] = [by_id[rule_set_id] for rule_set_id in ordered_ids]
            self._touch(workspace)
            self._save(workspace)
        return ordered_ids

    @_serialized_rule_operation
    def move_custom_rule(self, rule_id: str, direction: str) -> int:
        workspace = self._load()
        assert workspace is not None
        rules = workspace.get("customRules") or []
        index = next((i for i, item in enumerate(rules) if item.get("id") == rule_id), -1)
        if index < 0:
            raise KeyError(rule_id)
        placement = str(rules[index].get("placement") or "before")
        same_indices = [i for i, item in enumerate(rules) if str(item.get("placement") or "before") == placement]
        pos = same_indices.index(index)
        target_pos = pos - 1 if direction == "up" else pos + 1
        target_pos = max(0, min(target_pos, len(same_indices) - 1))
        target_index = same_indices[target_pos]
        if target_index != index:
            rules[index], rules[target_index] = rules[target_index], rules[index]
            self._touch(workspace)
            self._save(workspace)
        return target_pos

    @_serialized_rule_operation
    def add_custom_rule(self, content: str, placement: str, note: str) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        rule = {"id": secrets.token_hex(8), "enabled": True, "content": content.strip(), "placement": placement, "note": note.strip()}
        workspace["customRules"].append(rule)
        self._touch(workspace)
        self._save(workspace)
        return rule

    @_serialized_rule_operation
    def update_custom_rule(self, rule_id: str, updates: dict[str, Any]) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        rule = next((item for item in workspace["customRules"] if item.get("id") == rule_id), None)
        if rule is None:
            raise KeyError(rule_id)
        rule.update(updates)
        self._touch(workspace)
        self._save(workspace)
        return rule

    @_serialized_rule_operation
    def delete_custom_rule(self, rule_id: str) -> None:
        workspace = self._load()
        assert workspace is not None
        before = len(workspace["customRules"])
        workspace["customRules"] = [item for item in workspace["customRules"] if item.get("id") != rule_id]
        if len(workspace["customRules"]) == before:
            raise KeyError(rule_id)
        self._touch(workspace)
        self._save(workspace)

    @_serialized_rule_operation
    def custom_rules_snapshot(self) -> list[dict[str, Any]]:
        workspace = self._load()
        assert workspace is not None
        return list(workspace.get("customRules") or [])

    @_serialized_rule_operation
    def replace_custom_rules(self, rules: list[dict[str, Any]]) -> dict[str, Any]:
        workspace = self._load()
        assert workspace is not None
        workspace["customRules"] = rules
        self._touch(workspace)
        self._save(workspace)
        return {"customRules": len(rules)}

    @_serialized_rule_operation
    def compile(self) -> tuple[dict[str, Any], dict[str, Any], list[str]]:
        workspace = self._load()
        assert workspace is not None
        config = self._base_config()
        policies = RULE_BUILTIN_POLICIES.copy()
        policies.update(str(item.get("name")) for item in (config.get("proxy-groups") or []) if item.get("name"))
        policies.update(str(item.get("name")) for item in (config.get("proxies") or []) if item.get("name"))
        clean_policies = {_clean_name(name): name for name in policies}
        before = [item for item in workspace.get("customRules") or [] if item.get("enabled", True) and item.get("placement", "before") == "before"]
        after = [item for item in workspace.get("customRules") or [] if item.get("enabled", True) and item.get("placement") == "after"]
        providers = {key: value for key, value in (config.get("rule-providers") or {}).items() if not str(key).startswith("ssslab-")}
        enabled: list[str] = []
        enabled.extend(str(item.get("content") or "").strip() for item in before)
        download_proxy = clean_policies.get("节点选择")
        for item in workspace.get("ruleSets") or []:
            if not item.get("enabled", True):
                continue
            url = str(item.get("url") or "").strip()
            if not url.startswith(("https://", "http://")):
                raise ValueError(f"规则集 {item.get('name') or '未命名'} 的 URL 无效")
            policy = str(item.get("policy") or "").strip()
            resolved_policy = policy if policy in policies else clean_policies.get(_clean_name(policy), policy)
            provider_id = self.provider_id(str(item.get("id")))
            if item.get("format") == "mrs" and item.get("behavior") == "classical":
                raise ValueError(f"规则集 {item.get('name') or '未命名'}：MRS 不支持 classical 内容")
            fmt = str(item.get("format") or "text")
            provider = {
                "type": "http",
                "url": url,
                "path": f"./ruleset/{provider_id}{_rule_provider_ext(fmt)}",
                "interval": max(300, int(item.get("interval") or 86400)),
                "behavior": item.get("behavior") or "classical",
                "format": fmt,
            }
            if download_proxy:
                provider["proxy"] = download_proxy
            providers[provider_id] = provider
            rule_line = f"RULE-SET,{provider_id},{resolved_policy},no-resolve" if item.get("noResolve") else f"RULE-SET,{provider_id},{resolved_policy}"
            enabled.append(rule_line)
        enabled.extend(str(item.get("content") or "").strip() for item in after)
        enabled.extend(str(item) for item in workspace.get("fallbackRules") or [])
        errors: list[str] = []
        for index, content in enumerate(enabled):
            parsed = _parsed_rule(content)
            if not content or parsed["type"] == "UNKNOWN" or not parsed["policy"]:
                errors.append(f"第 {index + 1} 条规则格式不完整")
            elif parsed["policy"] not in policies:
                errors.append(f"第 {index + 1} 条规则引用了不存在的策略：{parsed['policy']}")
            elif parsed["type"] == "MATCH" and index != len(enabled) - 1:
                errors.append(f"第 {index + 1} 条 MATCH 会遮蔽后续规则")
            elif parsed["type"] == "RULE-SET" and parsed["matcher"] not in providers:
                errors.append(f"第 {index + 1} 条规则引用了不存在的规则集：{parsed['matcher']}")
            if len(errors) >= 8:
                break
        if _parsed_rule(enabled[-1])["type"] != "MATCH":
            errors.append("最后一条启用规则必须是 MATCH，避免请求绕过规则链")
        if errors:
            raise ValueError("；".join(errors))
        config["rule-providers"] = providers
        config["rules"] = enabled
        return workspace, config, enabled

    @staticmethod
    def _inject_g94_if_active(config: dict[str, Any]) -> dict[str, Any]:
        if not g94_store.is_gateway_active():
            return config
        g94_raw = g94_store.get_raw()
        return inject_g94_direct_rules(
            config,
            api_base_url=g94_raw["apiBaseUrl"],
            gateway_url=g94_raw["gatewayUrl"],
            mantle_nodes=g94_raw["mantleNodes"],
        )

    async def apply(self, restoring: bool = False) -> dict[str, Any]:
        async with self.lock:
            try:
                workspace, config, enabled = await asyncio.to_thread(self.compile)
                config = await asyncio.to_thread(self._inject_g94_if_active, config)
                try:
                    await g94_supervisor.sync()
                except Exception:
                    logger.warning("g94 supervisor sync during rule apply failed", exc_info=True)
                payload = yaml.safe_dump(config, allow_unicode=True, sort_keys=False)
                await asyncio.to_thread(self._save_rendered_config, payload)
                await mihomo.reload_config(payload)
                workspace["appliedRevision"] = workspace.get("revision", 1)
                workspace["appliedAt"] = int(time.time())
                await asyncio.to_thread(self._save, workspace)
                self.last_error = None
                return {"ok": True, "revision": workspace["revision"], "rules": len(enabled), "restored": restoring}
            except Exception as exc:
                self.last_error = str(exc)
                raise

    async def prepare_managed_config(self) -> None:
        """Prepare the durable startup config without mutating the live core."""
        workspace = await asyncio.to_thread(self._load, False)
        if workspace and workspace.get("appliedRevision"):
            try:
                _, config, _ = await asyncio.to_thread(self.compile)
                config = await asyncio.to_thread(self._inject_g94_if_active, config)
                payload = yaml.safe_dump(config, allow_unicode=True, sort_keys=False)
                await asyncio.to_thread(self._save_rendered_config, payload)
            except Exception:
                logger.exception("failed to prepare durable mihomo config")


rule_workspace = RuleWorkspace()


class GitHubSyncStore:
    """Persist a GitHub Contents-API sync target for the custom-rule overlay.

    The custom rules edited in the 规则管理 workspace are the user's own
    override layer; this store keeps the target repository/branch/path and
    pushes or pulls that layer through the GitHub Contents API (no git binary).
    """

    def __init__(self, database: DatabaseFactory) -> None:
        self._database = database

    _REPOSITORY_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$")
    _INVALID_BRANCH_RE = re.compile(r"[\x00-\x20~^:?*\[\\]")
    _MAX_SYNC_BYTES = 2 * 1024 * 1024
    _MAX_RULES = 5000
    _RULE_ID_RE = re.compile(r"^[A-Za-z0-9_-]{1,64}$")

    @classmethod
    def _validated_target(cls, repo: str, branch: str, path: str) -> tuple[str, str, str]:
        repo = repo.strip().strip("/")
        branch = branch.strip()
        path = path.strip().strip("/")
        if not cls._REPOSITORY_RE.fullmatch(repo) or any(part in {".", ".."} for part in repo.split("/")):
            raise ValueError("仓库必须填写为 owner/repository")
        if branch:
            if (
                len(branch) > 200
                or cls._INVALID_BRANCH_RE.search(branch)
                or branch.startswith(("/", "."))
                or branch.endswith(("/", ".", ".lock"))
                or "//" in branch
                or ".." in branch
                or "@{" in branch
            ):
                raise ValueError("分支名称无效")
        if not path:
            raise ValueError("文件路径不能为空")
        if len(path) > 240:
            raise ValueError("文件路径最多 240 个字符")
        path_parts = path.split("/")
        if (
            any(part in {"", ".", ".."} for part in path_parts)
            or any(ord(character) < 32 for character in path)
            or any(character in path for character in ("\\", "?", "#"))
        ):
            raise ValueError("文件路径无效")
        return repo, branch, path

    @classmethod
    def _rules_from_payload(cls, payload: Any) -> list[dict[str, Any]]:
        if (
            not isinstance(payload, dict)
            or payload.get("version") != 1
            or payload.get("kind") != "egresscope-custom-rules"
            or not isinstance(payload.get("customRules"), list)
        ):
            raise ValueError("远程文件不是 Egresscope 自定义规则格式")
        if len(payload["customRules"]) > cls._MAX_RULES:
            raise ValueError(f"远程文件包含过多规则（上限 {cls._MAX_RULES} 条）")
        rules: list[dict[str, Any]] = []
        seen_ids: set[str] = set()
        for index, rule in enumerate(payload["customRules"], 1):
            if not isinstance(rule, dict):
                raise ValueError(f"远程文件第 {index} 条规则格式无效")
            content = str(rule.get("content") or "").strip()
            if not 3 <= len(content) <= 4096:
                raise ValueError(f"远程文件第 {index} 条规则内容长度无效")
            rule_id = str(rule.get("id") or "").strip()
            if not cls._RULE_ID_RE.fullmatch(rule_id) or rule_id in seen_ids:
                rule_id = secrets.token_hex(8)
            seen_ids.add(rule_id)
            enabled_value = rule.get("enabled", True)
            rules.append(
                {
                    "id": rule_id,
                    "content": content,
                    "placement": "after" if str(rule.get("placement")) == "after" else "before",
                    "note": str(rule.get("note") or "")[:300],
                    "enabled": enabled_value if isinstance(enabled_value, bool) else True,
                }
            )
        return rules

    def get(self) -> dict[str, Any]:
        with self._database() as connection:
            row = connection.execute("SELECT * FROM github_sync_settings WHERE id = 1").fetchone()
        return {
            "repo": str(row["repo"]) if row else "",
            "branch": str(row["branch"]) if row else "",
            "path": str(row["path"]) if row else "",
            "tokenConfigured": bool(row and row["token"]),
            "lastSyncAt": row["last_sync_at"] if row else None,
            "lastError": str(row["last_error"] or "") if row else "",
            "updatedAt": row["updated_at"] if row else None,
        }

    def update(self, repo: str, branch: str, path: str, token: str | None) -> dict[str, Any]:
        repo, branch, path = self._validated_target(repo, branch, path)
        with self._database() as connection:
            row = connection.execute("SELECT token FROM github_sync_settings WHERE id = 1").fetchone()
        existing_token = str(row["token"]) if row else ""
        stored_token = token.strip() if token else existing_token
        now = int(time.time())
        with self._database() as connection:
            connection.execute(
                """
                INSERT INTO github_sync_settings(id,repo,branch,path,token,last_sync_at,last_error,updated_at)
                VALUES(1,?,?,?,?,NULL,'',?)
                ON CONFLICT(id) DO UPDATE SET
                    repo=excluded.repo,branch=excluded.branch,path=excluded.path,
                    token=excluded.token,last_error='',updated_at=excluded.updated_at
                """,
                (repo, branch, path, stored_token, now),
            )
        return self.get()

    def record_error(self, message: str) -> None:
        with self._database() as connection:
            connection.execute(
                "UPDATE github_sync_settings SET last_error=?, updated_at=? WHERE id=1",
                (str(message)[:500], int(time.time())),
            )

    @staticmethod
    def _headers(token: str) -> dict[str, str]:
        return {
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "Egresscope/0.2",
        }

    def _token(self) -> str:
        with self._database() as connection:
            row = connection.execute("SELECT token FROM github_sync_settings WHERE id = 1").fetchone()
        if not row or not row["token"]:
            raise ValueError("请先配置 GitHub Token")
        return str(row["token"])

    async def _branch(self, client: httpx.AsyncClient, repo: str, configured: str) -> str:
        if configured:
            return configured
        response = await client.get(f"/repos/{repo}")
        response.raise_for_status()
        return str((response.json() or {}).get("default_branch") or "main")

    async def push(self, rules: list[dict[str, Any]]) -> dict[str, Any]:
        settings = self.get()
        token = self._token()
        payload = {
            "version": 1,
            "kind": "egresscope-custom-rules",
            "updatedAt": int(time.time()),
            "customRules": [
                {
                    "id": str(rule.get("id") or ""),
                    "content": str(rule.get("content") or "").strip(),
                    "placement": "after" if str(rule.get("placement")) == "after" else "before",
                    "note": str(rule.get("note") or "")[:300],
                    "enabled": bool(rule.get("enabled", True)),
                }
                for rule in rules
            ],
        }
        raw_payload = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode()
        if len(raw_payload) > self._MAX_SYNC_BYTES:
            raise ValueError("自定义规则过大，无法同步（上限 2 MiB）")
        encoded = base64.b64encode(raw_payload).decode()
        path = quote(settings["path"], safe="/")
        async with httpx.AsyncClient(
            base_url="https://api.github.com",
            headers=self._headers(token),
            timeout=httpx.Timeout(20, connect=8),
            follow_redirects=False,
            trust_env=False,
        ) as client:
            branch = await self._branch(client, settings["repo"], settings["branch"])
            remote_sha = ""
            try:
                existing = await client.get(f"/repos/{settings['repo']}/contents/{path}", params={"ref": branch})
                existing.raise_for_status()
                remote_sha = str((existing.json() or {}).get("sha") or "")
            except httpx.HTTPStatusError as exc:
                if exc.response.status_code != 404:
                    raise
            body: dict[str, Any] = {"message": "Sync custom rules from Egresscope panel", "content": encoded, "branch": branch}
            if remote_sha:
                body["sha"] = remote_sha
            response = await client.put(f"/repos/{settings['repo']}/contents/{path}", json=body)
            response.raise_for_status()
            result = response.json()
        commit_sha = str((result.get("commit") or {}).get("sha") or "")
        now = int(time.time())
        with self._database() as connection:
            connection.execute("UPDATE github_sync_settings SET last_sync_at=?, last_error='' WHERE id=1", (now,))
        return {"ok": True, "branch": branch, "commitSha": commit_sha[:12], "count": len(payload["customRules"]), "syncedAt": now}

    async def pull(self) -> list[dict[str, Any]]:
        settings = self.get()
        token = self._token()
        path = quote(settings["path"], safe="/")
        async with httpx.AsyncClient(
            base_url="https://api.github.com",
            headers=self._headers(token),
            timeout=httpx.Timeout(20, connect=8),
            follow_redirects=False,
            trust_env=False,
        ) as client:
            branch = await self._branch(client, settings["repo"], settings["branch"])
            response = await client.get(f"/repos/{settings['repo']}/contents/{path}", params={"ref": branch})
            if response.status_code == 404:
                raise ValueError("远程路径下没有该文件，请先推送或检查路径")
            response.raise_for_status()
            data = response.json()
            if data.get("encoding") not in {None, "base64"}:
                raise ValueError("远程文件编码不受支持")
            try:
                encoded = "".join(str(data.get("content") or "").split())
                if len(encoded) > ((self._MAX_SYNC_BYTES + 2) // 3) * 4:
                    raise ValueError("远程文件过大，无法同步（上限 2 MiB）")
                raw_content = base64.b64decode(encoded, validate=True)
                if len(raw_content) > self._MAX_SYNC_BYTES:
                    raise ValueError("远程文件过大，无法同步（上限 2 MiB）")
                content = raw_content.decode("utf-8")
            except (binascii.Error, UnicodeDecodeError) as exc:
                raise ValueError("远程文件不是有效的文本内容") from exc
            try:
                payload = json.loads(content)
            except json.JSONDecodeError as exc:
                raise ValueError("远程文件不是有效的 JSON 格式") from exc
        return self._rules_from_payload(payload)


github_sync = GitHubSyncStore(_db)






async def _handle_traffic_anomaly(
    action_id: int,
    connection: dict[str, Any],
    anomaly_settings: dict[str, Any],
) -> None:
    """Classify and, when explicitly enabled, execute one constrained response."""
    traffic = int(connection.get("windowTraffic") or 0)
    window_seconds = int(connection.get("windowSeconds") or DEFAULT_WINDOW_SECONDS)
    window_minutes = max(1, round(window_seconds / 60))
    autonomous = bool(anomaly_settings.get("autonomous"))
    policy = str(anomaly_settings.get("actionPolicy") or "ai")
    decision = policy
    reason = f"同一设备访问同一目标在 {window_minutes} 分钟内达到管理员设置的流量阈值"
    try:
        if policy == "ai":
            result = await traffic_anomaly_ai.decide(connection, autonomous=autonomous)
            decision = result["decision"]
            reason = result["reason"]
    except Exception as exc:
        logger.warning("traffic anomaly AI decision failed", exc_info=True)
        decision = "alert"
        reason = f"AI 分析失败：{type(exc).__name__}"

    if autonomous and policy == "ai" and decision == "alert":
        fallback_decision, fallback_reason = fallback_autonomous_decision(connection)
        decision = fallback_decision
        reason = f"{reason}；{fallback_reason}" if reason else fallback_reason

    host = str(connection.get("host") or "")
    destination_ip = str(connection.get("destinationIP") or "")
    target = host or destination_ip or "未知目标"
    affected_ids = list(dict.fromkeys(str(item) for item in connection.get("affectedConnectionIds") or [] if item))
    title = "检测到异常流量"
    detail = {
        "actionId": action_id,
        "connectionId": connection.get("id"),
        "affectedConnectionIds": affected_ids,
        "affectedConnections": len(affected_ids),
        "device": connection.get("device"),
        "sourceIP": connection.get("sourceIP"),
        "target": target,
        "trafficBytes": traffic,
        "windowSeconds": window_seconds,
        "decision": decision,
        "reason": reason,
        "policy": connection.get("policy"),
        "node": connection.get("node"),
    }
    if not autonomous or decision == "alert":
        await asyncio.to_thread(
            traffic_anomalies.complete,
            action_id,
            decision=decision,
            reason=reason,
            status="alerted",
        )
        await asyncio.to_thread(
            _record_gateway_event,
            "warning",
            "traffic-anomaly",
            title,
            f"{connection.get('device')} 在 {window_minutes} 分钟内访问 {target} 已使用 {_human_bytes(traffic)}；建议：{_anomaly_decision_label(decision)}。",
            detail,
            f"traffic-anomaly:{action_id}",
        )
        return

    cooldown_since = int(time.time()) - int(anomaly_settings.get("cooldownSeconds") or 3600)
    if await asyncio.to_thread(traffic_anomalies.recent_target_action, host, destination_ip, cooldown_since):
        await asyncio.to_thread(
            traffic_anomalies.complete,
            action_id,
            decision=decision,
            reason=f"{reason}；同一目标仍在冷却期，未重复写规则",
            status="skipped",
        )
        return

    rule_content = ""
    try:
        rule_content = target_rule(connection, decision)
        summary = await asyncio.to_thread(rule_workspace.summary)
        existing = next(
            (
                item for item in summary.get("customRules") or []
                if str(item.get("content") or "").casefold() == rule_content.casefold() and item.get("enabled", True)
            ),
            None,
        )
        if existing is None:
            await asyncio.to_thread(
                rule_workspace.add_custom_rule,
                rule_content,
                "before",
                f"异常守卫：{connection.get('device')} · {target}",
            )
            await rule_workspace.apply()
        if not affected_ids:
            connection_id = str(connection.get("id") or "")
            affected_ids = [connection_id] if connection_id else []
        closed, failed = await mihomo.close_connections(affected_ids)
        if failed:
            raise RuntimeError(f"{failed} 个受影响连接终止失败")
        await asyncio.to_thread(
            traffic_anomalies.complete,
            action_id,
            decision=decision,
            reason=reason,
            status="executed",
            rule_content=rule_content,
        )
        await asyncio.to_thread(
            _record_gateway_event,
            "warning",
            "traffic-anomaly",
            "异常流量已自动处置",
            f"已终止 {connection.get('device')} 到 {target} 的 {closed} 个活动连接，并写入规则：{rule_content}",
            {**detail, "rule": rule_content, "executed": True, "closedConnections": closed},
            f"traffic-anomaly:{action_id}",
        )
        await asyncio.to_thread(
            _record_audit,
            None,
            "auto_mitigate",
            "traffic_anomaly",
            str(action_id),
            "ok",
            {**detail, "rule": rule_content},
        )
    except Exception as exc:
        logger.exception("traffic anomaly automatic mitigation failed")
        await asyncio.to_thread(
            traffic_anomalies.complete,
            action_id,
            decision=decision if decision in {"block", "direct", "alert"} else "alert",
            reason=reason,
            status="failed",
            rule_content=rule_content,
            error=str(exc),
        )
        await asyncio.to_thread(
            _record_gateway_event,
            "error",
            "traffic-anomaly",
            "异常连接自动处置失败",
            f"{connection.get('device')} 到 {target} 的连接已触发告警，但规则或连接操作失败。",
            {**detail, "error": type(exc).__name__},
            f"traffic-anomaly:{action_id}",
        )


def _human_bytes(value: int) -> str:
    amount = float(max(0, value))
    units = ("B", "KiB", "MiB", "GiB", "TiB")
    unit = units[0]
    for unit in units:
        if amount < 1024 or unit == units[-1]:
            break
        amount /= 1024
    return f"{amount:.1f} {unit}"


def _anomaly_decision_label(decision: str) -> str:
    return {"block": "阻断目标", "direct": "改走直连", "alert": "仅提醒"}.get(decision, "仅提醒")


def _clean_name(name: str) -> str:
    cleaned = re.sub(r"^[^A-Za-z0-9\u3400-\u9fff\[]+", "", name or "").strip()
    return cleaned or name


REGION_FLAGS = (
    (("香港", "Hong Kong", "HKG"), "🇭🇰"),
    (("台湾", "Taiwan", "TPE"), "🇨🇳"),
    (("新加坡", "狮城", "Singapore", "SGP"), "🇸🇬"),
    (("日本", "Japan", "Tokyo", "Osaka", "NRT", "KIX"), "🇯🇵"),
    (("美国", "United States", "USA", "Los Angeles", "San Jose", "LAX", "SJC"), "🇺🇸"),
    (("英国", "United Kingdom", "London", "GBR"), "🇬🇧"),
    (("韩国", "Korea", "Seoul", "ICN"), "🇰🇷"),
    (("德国", "Germany", "Frankfurt", "FRA"), "🇩🇪"),
    (("法国", "France", "Paris", "CDG"), "🇫🇷"),
    (("加拿大", "Canada", "Toronto", "YTO"), "🇨🇦"),
    (("澳大利亚", "澳洲", "Australia", "Sydney", "SYD"), "🇦🇺"),
)


_EMOJI_RE = re.compile(r"[\U0001F000-\U0001FAFF\u2600-\u27BF\u2B00-\u2BFF\uFE0F\u2190-\u21FF]")


def _display_name(name: str) -> str:
    """Display form that preserves a provider's emoji; infer a flag only for plain names.

    Never rewrites the mihomo id — this only shapes what the panel renders.
    """
    raw = (name or "").strip()
    if _EMOJI_RE.search(raw):
        return raw
    cleaned = _clean_name(raw)
    lowered = cleaned.casefold()
    for keywords, flag in REGION_FLAGS:
        if any(keyword.casefold() in lowered for keyword in keywords):
            return f"{flag} {cleaned}"
    return cleaned


def _display_node_name(name: str) -> str:
    return _display_name(name)


def _duration(start: str | None) -> str:
    if not start:
        return "—"
    try:
        begun = datetime.fromisoformat(start.replace("Z", "+00:00"))
        seconds = max(0, int((datetime.now(timezone.utc) - begun).total_seconds()))
        return f"{seconds // 3600:02d}:{seconds % 3600 // 60:02d}:{seconds % 60:02d}"
    except (ValueError, TypeError):
        return "—"


def _start_timestamp(start: str | None, fallback: int) -> int:
    if not start:
        return fallback
    try:
        return int(datetime.fromisoformat(start.replace("Z", "+00:00")).timestamp())
    except (ValueError, TypeError):
        return fallback


def _aliases() -> dict[str, str]:
    try:
        payload = json.loads(settings.device_aliases_path.read_text())
        return payload if isinstance(payload, dict) else {}
    except (OSError, json.JSONDecodeError):
        return {}


SERVICE_DOMAINS: tuple[tuple[str, tuple[str, ...]], ...] = (
    ("OpenAI", ("openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com", "chatgpt.livekit.cloud")),
    ("Telegram", ("telegram.org", "telegram.me", "t.me", "telegra.ph")),
    ("X (Twitter)", ("x.com", "twitter.com", "twimg.com", "t.co")),
    ("GitHub", ("github.com", "githubusercontent.com", "githubassets.com", "githubcopilot.com")),
    ("Microsoft", ("microsoft.com", "microsoftonline.com", "windows.com", "windowsupdate.com", "live.com", "office.com", "office365.com", "outlook.com", "azure.com")),
    ("Apple", ("apple.com", "icloud.com", "mzstatic.com", "apple-dns.net")),
    ("Google", ("google.com", "googleapis.com", "gstatic.com", "youtube.com", "ytimg.com")),
    ("Cloudflare", ("cloudflare.com", "cloudflare-dns.com", "workers.dev")),
)


def _service_for(host: str, destination_ip: str) -> tuple[str, str]:
    target = (host or destination_ip or "未知目标").strip().lower().rstrip(".")
    if not host:
        return "Direct IP", target
    for service, domains in SERVICE_DOMAINS:
        if any(target == domain or target.endswith(f".{domain}") for domain in domains):
            return service, target
    parts = target.split(".")
    label = parts[-2].replace("-", " ").title() if len(parts) >= 2 else target
    return label, target


class TrafficCollector:
    def __init__(self) -> None:
        self.online = False
        self.error: str | None = None
        self.version = "unknown"
        self.started = time.monotonic()
        self.started_at = int(time.time())
        self.connections: list[dict[str, Any]] = []
        self.devices: list[dict[str, Any]] = []
        self.chains: list[dict[str, Any]] = []
        self.timeline: deque[dict[str, Any]] = deque(maxlen=900)
        self.up_rate = 0
        self.down_rate = 0
        self.total_up = 0
        self.total_down = 0
        self._previous_connections: dict[str, tuple[int, int, float]] = {}
        self._previous_totals: tuple[int, int, float] | None = None
        self._stop = asyncio.Event()
        self._last_persist = 0.0
        self._pending_total_up = 0
        self._pending_total_down = 0
        self._pending_interval = 0.0
        self._detail_pending: dict[tuple[str, str, str, str], dict[str, int]] = {}
        self._flow_pending: dict[tuple[str, str, str], dict[str, int]] = {}
        self._anomaly_window = TargetTrafficWindow()
        self._anomaly_tasks: set[asyncio.Task[Any]] = set()
        self._last_version_fetch = 0.0
        self._dashboard_cache: dict[tuple[str, tuple[str, ...] | None], tuple[float, dict[str, Any]]] = {}
        self._dashboard_cache_lock = threading.Lock()

    def initialize(self) -> None:
        """Restore rate cursors and a useful chart window before polling resumes."""
        now = int(time.time())
        with _db() as connection:
            state = {row["key"]: (int(row["value"]), int(row["updated_at"])) for row in connection.execute("SELECT key,value,updated_at FROM collector_state")}
            upload_state = state.get("mihomo_upload_total")
            download_state = state.get("mihomo_download_total")
            if upload_state and download_state:
                seen_at = max(upload_state[1], download_state[1])
                self._previous_totals = (upload_state[0], download_state[0], float(seen_at))
            # connection_cursors only ever holds the connections present at the
            # last persist cycle (each persist replaces the whole table), so
            # restoring every row is bounded by the concurrent connection count.
            # A narrow 300s window made long-lived connections that survived a
            # panel restart look brand new, double-counting their cumulative
            # bytes on the first sample after the restart.
            cursor_rows = connection.execute(
                "SELECT id,upload_bytes,download_bytes,seen_at FROM connection_cursors",
            ).fetchall()
            self._previous_connections = {
                str(row["id"]): (int(row["upload_bytes"]), int(row["download_bytes"]), float(row["seen_at"]))
                for row in cursor_rows
            }
            history = connection.execute(
                "SELECT ts,SUM(up_bytes) up,SUM(down_bytes) down,MAX(interval_seconds) interval_seconds FROM traffic_samples WHERE ts >= ? GROUP BY ts ORDER BY ts DESC LIMIT 900",
                (now - 3600,),
            ).fetchall()
            anomaly_history = connection.execute(
                """
                SELECT ts,device,host,SUM(up_bytes) up,SUM(down_bytes) down
                FROM traffic_detail_samples
                WHERE ts >= ? AND exit_mode = 'proxy'
                GROUP BY ts,device,host
                ORDER BY ts
                """,
                (now - DEFAULT_WINDOW_SECONDS,),
            ).fetchall()
        for row in reversed(history):
            ts = int(row["ts"])
            elapsed = max(1, int(row["interval_seconds"] or 10))
            self.timeline.append({"time": _display_datetime(ts).strftime("%H:%M:%S"), "up": round(int(row["up"] or 0) / elapsed), "down": round(int(row["down"] or 0) / elapsed)})
        for row in anomaly_history:
            self._anomaly_window.record(
                int(row["ts"]),
                str(row["device"]),
                str(row["host"]),
                int(row["up"] or 0),
                int(row["down"] or 0),
            )

    async def run(self) -> None:
        while not self._stop.is_set():
            before = time.monotonic()
            try:
                await self.sample()
            except Exception as exc:  # a dead core must not kill the audit service
                was_online = self.online
                self.online = False
                self.error = type(exc).__name__
                if was_online:
                    await asyncio.to_thread(
                        _record_gateway_event,
                        "error",
                        "gateway",
                        "网关连接中断",
                        "控制面暂时无法读取 mihomo 状态，系统会继续自动重试。",
                        {"error": type(exc).__name__},
                        f"gateway-offline:{int(time.time()) // 60}",
                    )
                logger.exception("traffic collector sample failed")
            elapsed = time.monotonic() - before
            try:
                await asyncio.wait_for(self._stop.wait(), timeout=max(.2, settings.poll_interval - elapsed))
            except asyncio.TimeoutError:
                pass

    def stop(self) -> None:
        self._stop.set()

    async def sample(self) -> None:
        was_online = self.online
        # The version is effectively static between core restarts.  Reading it
        # alongside every one-second connection sample doubles controller
        # traffic and makes a slow /version response stall the live collector.
        if self.version == "unknown" or time.monotonic() - self._last_version_fetch >= 60:
            payload, version = await asyncio.gather(mihomo.get("/connections"), mihomo.get("/version"))
            self.version = version.get("version", "unknown")
            self._last_version_fetch = time.monotonic()
        else:
            payload = await mihomo.get("/connections")
        sampled_at = time.monotonic()
        sampled_wall = time.time()
        wall_time = int(sampled_wall)
        aliases = _aliases()
        raw_connections = payload.get("connections") or []
        current: dict[str, tuple[int, int, float]] = {}
        transformed: list[dict[str, Any]] = []
        session_rows: list[tuple[Any, ...]] = []
        anomaly_deltas: dict[tuple[str, str], list[int]] = defaultdict(lambda: [0, 0])
        device_rollup: dict[str, dict[str, Any]] = defaultdict(lambda: {"active": 0, "up": 0, "down": 0, "total": 0})
        chain_rollup: dict[str, int] = defaultdict(int)
        try:
            rule_catalog = rule_workspace.match_catalog()
        except Exception:
            logger.exception("rule match catalog unavailable")
            rule_catalog = {"providers": {}, "custom": {}, "fallback": {}}

        for connection in raw_connections:
            connection_id = str(connection.get("id", ""))
            upload = int(connection.get("upload") or 0)
            download = int(connection.get("download") or 0)
            previous = self._previous_connections.get(connection_id)
            delta_time = sampled_wall - previous[2] if previous else 0
            up_rate = max(0, (upload - previous[0]) / delta_time) if previous and delta_time else 0
            down_rate = max(0, (download - previous[1]) / delta_time) if previous and delta_time else 0
            connection_up_delta = max(0, upload - previous[0]) if previous else (upload if self._previous_totals else 0)
            connection_down_delta = max(0, download - previous[1]) if previous else (download if self._previous_totals else 0)
            current[connection_id] = (upload, download, sampled_wall)
            metadata = connection.get("metadata") or {}
            source_ip = metadata.get("sourceIP") or "unknown"
            destination_ip = str(metadata.get("destinationIP") or "")
            host = str(metadata.get("host") or "")
            service, target = _service_for(host, destination_ip)
            device_name = aliases.get(source_ip, source_ip)
            raw_chain = [str(item) for item in (connection.get("chains") or [])]
            display_chain = list(reversed(raw_chain))
            if not display_chain:
                display_chain = ["DIRECT"]
            exit_mode = "direct" if "DIRECT" in display_chain else "proxy"
            detail_key = (source_ip, service, target, exit_mode)
            detail = self._detail_pending.setdefault(detail_key, {"up": 0, "down": 0, "connections": 0})
            detail["up"] += connection_up_delta
            detail["down"] += connection_down_delta
            if not previous:
                detail["connections"] += 1
            raw_rule_type = str(connection.get("rule") or "")
            raw_rule_payload = str(connection.get("rulePayload") or "")
            rule_match = rule_workspace.resolve_match(raw_rule_type, raw_rule_payload, rule_catalog)
            rule_name = rule_match["label"]
            flow_key = (source_ip, rule_name, json.dumps(display_chain, ensure_ascii=False, separators=(",", ":")))
            flow_detail = self._flow_pending.setdefault(flow_key, {"up": 0, "down": 0})
            flow_detail["up"] += connection_up_delta
            flow_detail["down"] += connection_down_delta
            chain_key = display_chain[-2] if len(display_chain) > 1 else display_chain[-1]
            total = upload + download
            row = {
                "id": connection_id,
                "device": device_name,
                "sourceIP": source_ip,
                "host": host,
                "destinationIP": destination_ip,
                "destinationPort": metadata.get("destinationPort") or "",
                "network": metadata.get("network") or "tcp",
                "rule": rule_name,
                "ruleType": rule_match["type"],
                "rulePayload": rule_match["payload"],
                "ruleSource": rule_match["source"],
                "ruleSourceId": rule_match["sourceId"],
                "ruleSourceLabel": rule_match["sourceLabel"],
                "ruleDetail": rule_match["detail"],
                "chain": display_chain,
                "upRate": round(up_rate),
                "downRate": round(down_rate),
                "upload": upload,
                "download": download,
                "duration": _duration(connection.get("start")),
            }
            row["service"] = service
            row["route"] = exit_mode
            row["policy"] = "DIRECT" if exit_mode == "direct" else (display_chain[-2] if len(display_chain) > 1 else display_chain[-1])
            row["node"] = "DIRECT" if exit_mode == "direct" else display_chain[-1]
            anomaly_target = normalized_target(host, destination_ip)
            if exit_mode == "proxy" and anomaly_target and (connection_up_delta or connection_down_delta):
                anomaly_delta = anomaly_deltas[(source_ip, anomaly_target)]
                anomaly_delta[0] += connection_up_delta
                anomaly_delta[1] += connection_down_delta
            transformed.append(row)
            session_rows.append(
                (
                    connection_id,
                    source_ip,
                    host,
                    destination_ip,
                    str(metadata.get("destinationPort") or ""),
                    str(metadata.get("network") or "tcp"),
                    rule_name,
                    json.dumps(display_chain, ensure_ascii=False, separators=(",", ":")),
                    _start_timestamp(connection.get("start"), wall_time),
                    wall_time,
                    upload,
                    download,
                    rule_match["type"],
                    rule_match["payload"],
                    rule_match["source"],
                    rule_match["sourceId"],
                    rule_match["label"],
                )
            )
            device = device_rollup[source_ip]
            device.update({"name": device_name, "ip": source_ip})
            device["active"] += 1
            device["up"] += up_rate
            device["down"] += down_rate
            device["total"] += total
            chain_rollup[chain_key] += total

        totals = (int(payload.get("uploadTotal") or 0), int(payload.get("downloadTotal") or 0), sampled_wall)
        delta_up = delta_down = 0
        sample_interval = 10
        if self._previous_totals:
            delta_time = sampled_wall - self._previous_totals[2]
            sample_interval = max(1, round(delta_time))
            delta_up = max(0, totals[0] - self._previous_totals[0])
            delta_down = max(0, totals[1] - self._previous_totals[1])
            self._pending_total_up += delta_up
            self._pending_total_down += delta_down
            self._pending_interval += max(0, delta_time)
            if delta_time:
                self.up_rate = round(delta_up / delta_time)
                self.down_rate = round(delta_down / delta_time)
        self._previous_totals = totals
        self._previous_connections = current
        self.total_up, self.total_down = totals[:2]
        self.connections = sorted(transformed, key=lambda row: row["upRate"] + row["downRate"], reverse=True)
        self.devices = sorted(device_rollup.values(), key=lambda row: row["up"] + row["down"], reverse=True)
        chain_total = sum(chain_rollup.values()) or 1
        self.chains = [
            {"name": name, "value": value, "percent": round(value / chain_total * 100, 1)}
            for name, value in sorted(chain_rollup.items(), key=lambda item: item[1], reverse=True)[:5]
        ]
        self.timeline.append({"time": _display_datetime().strftime("%H:%M:%S"), "up": self.up_rate, "down": self.down_rate})
        self.online = True
        self.error = None
        if not was_online:
            await asyncio.to_thread(
                _record_gateway_event,
                "info",
                "gateway",
                "网关已连接",
                "mihomo 控制面和流量采集均已恢复。",
                {"version": self.version},
                f"gateway-online:{int(time.time()) // 60}",
            )

        if sampled_at - self._last_persist >= 10:
            detail_rows = [(wall_time, device, service, host, exit_mode, values["up"], values["down"], values["connections"]) for (device, service, host, exit_mode), values in self._detail_pending.items()]
            flow_rows = [(wall_time, device, rule, chain, values["up"], values["down"]) for (device, rule, chain), values in self._flow_pending.items() if values["up"] or values["down"]]
            cursor_rows = [(connection_id, values[0], values[1], wall_time) for connection_id, values in current.items()]
            await asyncio.to_thread(
                self._persist,
                wall_time,
                self._pending_total_up,
                self._pending_total_down,
                max(1, round(self._pending_interval)),
                detail_rows,
                flow_rows,
                cursor_rows,
                session_rows,
                totals[:2],
            )
            self._last_persist = sampled_at
            self._pending_total_up = 0
            self._pending_total_down = 0
            self._pending_interval = 0.0
            self._detail_pending = {}
            self._flow_pending = {}
            # Persisted aggregates changed.  The next dashboard request should
            # rebuild the historical snapshot once; concurrent clients then
            # share that result while live rates/connections stay uncached.
            with self._dashboard_cache_lock:
                self._dashboard_cache.clear()

        anomaly_settings = await asyncio.to_thread(traffic_anomalies.get_settings)
        if anomaly_settings["enabled"]:
            threshold = int(anomaly_settings["thresholdBytes"])
            window_seconds = int(anomaly_settings.get("windowSeconds") or DEFAULT_WINDOW_SECONDS)
            self._anomaly_window.prune(wall_time, window_seconds)
            for (source_ip, target), (upload_delta, download_delta) in anomaly_deltas.items():
                self._anomaly_window.record(wall_time, source_ip, target, upload_delta, download_delta)
                usage = self._anomaly_window.usage(source_ip, target, wall_time, window_seconds)
                if usage["traffic"] < threshold:
                    continue
                matching = [
                    row for row in transformed
                    if row["route"] == "proxy"
                    and row["sourceIP"] == source_ip
                    and normalized_target(row["host"], row["destinationIP"]) == target
                ]
                if not matching:
                    continue
                representative = max(matching, key=lambda row: int(row["upload"]) + int(row["download"]))
                if is_protected_target(representative["host"], representative["destinationIP"], anomaly_settings["protectedTargets"]):
                    continue
                candidate = {
                    **representative,
                    "windowTraffic": usage["traffic"],
                    "windowUpload": usage["upload"],
                    "windowDownload": usage["download"],
                    "windowSeconds": window_seconds,
                    "affectedConnectionIds": [row["id"] for row in matching if row.get("id")],
                    "anomalyKey": f"{source_ip}:{target}:{wall_time}",
                }
                action_id = await asyncio.to_thread(
                    traffic_anomalies.reserve,
                    candidate,
                    threshold,
                    window_seconds,
                )
                if action_id is None:
                    continue
                task = asyncio.create_task(_handle_traffic_anomaly(action_id, candidate, anomaly_settings))
                self._anomaly_tasks.add(task)
                task.add_done_callback(self._anomaly_tasks.discard)

    def _persist(
        self,
        ts: int,
        delta_up: int,
        delta_down: int,
        sample_interval: int,
        detail_rows: list[tuple[Any, ...]],
        flow_rows: list[tuple[Any, ...]],
        cursor_rows: list[tuple[Any, ...]],
        session_rows: list[tuple[Any, ...]],
        core_totals: tuple[int, int],
    ) -> None:
        grouped: dict[tuple[str, str], list[int]] = defaultdict(lambda: [0, 0])
        for row in flow_rows:
            try:
                chain_items = [str(item) for item in json.loads(str(row[3]))]
            except (json.JSONDecodeError, TypeError):
                chain_items = [str(row[3])]
            if "DIRECT" in chain_items:
                leaf = "DIRECT"
            elif len(chain_items) > 1:
                leaf = chain_items[-2]
            else:
                leaf = chain_items[-1] if chain_items else "UNKNOWN"
            grouped[(str(row[1]), leaf)][0] += int(row[4])
            grouped[(str(row[1]), leaf)][1] += int(row[5])

        entries = sorted(grouped.items())

        def reconcile(values: list[int], target: int) -> tuple[list[int], int]:
            raw_total = sum(values)
            if raw_total <= target:
                return values, target - raw_total
            if not raw_total:
                return [0] * len(values), target
            scaled = [value * target // raw_total for value in values]
            remainder = target - sum(scaled)
            for index in sorted(range(len(values)), key=lambda item: values[item] * target % raw_total, reverse=True)[:remainder]:
                scaled[index] += 1
            return scaled, 0

        up_values, unknown_up = reconcile([values[0] for _, values in entries], delta_up)
        down_values, unknown_down = reconcile([values[1] for _, values in entries], delta_down)
        active_by_device = {str(device["ip"]): int(device["active"]) for device in self.devices}
        rows = [
            (ts, key[0], key[1], up_values[index], down_values[index], active_by_device.get(key[0], 0), sample_interval)
            for index, (key, _) in enumerate(entries)
            if up_values[index] or down_values[index]
        ]
        if unknown_up or unknown_down:
            rows.append((ts, "unknown", "UNKNOWN", unknown_up, unknown_down, 0, sample_interval))
        cutoff = ts - settings.retention_days * 86400
        connection_cutoff = ts - max(settings.retention_days, CONNECTION_SESSION_RETENTION_DAYS) * 86400
        day_start = _calendar_start("day", ts)
        daily_rows = [(day_start, row[1], row[2], row[3], row[4], row[5], 1) for row in rows]
        daily_detail_rows = [(day_start, row[1], row[2], row[3], row[4], row[5], row[6], row[7]) for row in detail_rows]
        daily_flow_rows = [(day_start, row[1], row[2], row[3], row[4], row[5]) for row in flow_rows]
        class_totals: dict[tuple[str, str], list[int]] = defaultdict(lambda: [0, 0])
        for row in rows:
            route_class = "direct" if row[2] == "DIRECT" else "unknown" if row[2] == "UNKNOWN" else "proxy"
            class_totals[(str(row[1]), route_class)][0] += int(row[3])
            class_totals[(str(row[1]), route_class)][1] += int(row[4])
        daily_class_rows = [
            (day_start, device, route_class, values[0], values[1])
            for (device, route_class), values in class_totals.items()
        ]
        with _db() as connection:
            connection.executemany("INSERT INTO traffic_samples(ts,device,chain,up_bytes,down_bytes,active,interval_seconds) VALUES(?,?,?,?,?,?,?)", rows)
            connection.executemany("INSERT INTO traffic_detail_samples(ts,device,service,host,exit_mode,up_bytes,down_bytes,connections) VALUES(?,?,?,?,?,?,?,?)", detail_rows)
            connection.executemany("INSERT INTO traffic_flow_samples VALUES(?,?,?,?,?,?)", flow_rows)
            connection.executemany(
                """
                INSERT INTO traffic_daily_rollups(day_start,device,chain,up_bytes,down_bytes,active_peak,samples)
                VALUES(?,?,?,?,?,?,?)
                ON CONFLICT(day_start,device,chain) DO UPDATE SET
                    up_bytes=up_bytes+excluded.up_bytes,
                    down_bytes=down_bytes+excluded.down_bytes,
                    active_peak=MAX(active_peak,excluded.active_peak),
                    samples=samples+excluded.samples
                """,
                daily_rows,
            )
            connection.executemany(
                """
                INSERT INTO traffic_detail_daily_rollups(day_start,device,service,host,exit_mode,up_bytes,down_bytes,connections)
                VALUES(?,?,?,?,?,?,?,?)
                ON CONFLICT(day_start,device,service,host,exit_mode) DO UPDATE SET
                    up_bytes=up_bytes+excluded.up_bytes,
                    down_bytes=down_bytes+excluded.down_bytes,
                    connections=connections+excluded.connections
                """,
                daily_detail_rows,
            )
            connection.executemany(
                """
                INSERT INTO traffic_flow_daily_rollups(day_start,device,rule,chain,up_bytes,down_bytes)
                VALUES(?,?,?,?,?,?)
                ON CONFLICT(day_start,device,rule,chain) DO UPDATE SET
                    up_bytes=up_bytes+excluded.up_bytes,
                    down_bytes=down_bytes+excluded.down_bytes
                """,
                daily_flow_rows,
            )
            connection.executemany(
                """
                INSERT INTO traffic_class_daily_rollups(day_start,device,route_class,up_bytes,down_bytes)
                VALUES(?,?,?,?,?)
                ON CONFLICT(day_start,device,route_class) DO UPDATE SET
                    up_bytes=up_bytes+excluded.up_bytes,
                    down_bytes=down_bytes+excluded.down_bytes
                """,
                daily_class_rows,
            )
            peak_updates: dict[tuple[str, str], list[float]] = {}
            for row in rows:
                interval = max(int(row[6] or 1), 1)
                up_rate = float(row[3] or 0) / interval
                down_rate = float(row[4] or 0) / interval
                pk = ("device", str(row[1]))
                cur = peak_updates.get(pk)
                if cur is None:
                    peak_updates[pk] = [up_rate, down_rate]
                else:
                    if up_rate > cur[0]:
                        cur[0] = up_rate
                    if down_rate > cur[1]:
                        cur[1] = down_rate
            for row in flow_rows:
                up_rate = float(row[4] or 0) / 10.0
                down_rate = float(row[5] or 0) / 10.0
                pk = ("exit", str(row[3]))
                cur = peak_updates.get(pk)
                if cur is None:
                    peak_updates[pk] = [up_rate, down_rate]
                else:
                    if up_rate > cur[0]:
                        cur[0] = up_rate
                    if down_rate > cur[1]:
                        cur[1] = down_rate
            if peak_updates:
                connection.executemany(
                    """
                    INSERT INTO runtime_peak_rates(scope,key,peak_up_rate,peak_down_rate,updated_at)
                    VALUES(?,?,?,?,?)
                    ON CONFLICT(scope,key) DO UPDATE SET
                        peak_up_rate=MAX(peak_up_rate,excluded.peak_up_rate),
                        peak_down_rate=MAX(peak_down_rate,excluded.peak_down_rate),
                        updated_at=excluded.updated_at
                    """,
                    [
                        (scope, key, values[0], values[1], ts)
                        for (scope, key), values in peak_updates.items()
                    ],
                )
            connection.executemany(
                """
                INSERT INTO connection_sessions(
                    id,device,host,destination_ip,destination_port,network,rule,chain,
                    started_at,last_seen_at,upload_bytes,download_bytes,
                    rule_type,rule_payload,rule_source,rule_source_id,rule_label
                ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
                ON CONFLICT(id) DO UPDATE SET
                    device=excluded.device,
                    host=excluded.host,
                    destination_ip=excluded.destination_ip,
                    destination_port=excluded.destination_port,
                    network=excluded.network,
                    rule=excluded.rule,
                    chain=excluded.chain,
                    last_seen_at=excluded.last_seen_at,
                    ended_at=NULL,
                    upload_bytes=excluded.upload_bytes,
                    download_bytes=excluded.download_bytes,
                    rule_type=excluded.rule_type,
                    rule_payload=excluded.rule_payload,
                    rule_source=excluded.rule_source,
                    rule_source_id=excluded.rule_source_id,
                    rule_label=excluded.rule_label
                """,
                session_rows,
            )
            connection.execute(
                "UPDATE connection_sessions SET ended_at = ? WHERE ended_at IS NULL AND last_seen_at < ?",
                (ts, ts),
            )
            connection.execute("DELETE FROM connection_cursors")
            connection.executemany("INSERT INTO connection_cursors(id,upload_bytes,download_bytes,seen_at) VALUES(?,?,?,?)", cursor_rows)
            connection.executemany(
                "INSERT INTO collector_state(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at",
                (("mihomo_upload_total", core_totals[0], ts), ("mihomo_download_total", core_totals[1], ts)),
            )
            connection.execute("DELETE FROM traffic_samples WHERE ts < ?", (cutoff,))
            connection.execute("DELETE FROM traffic_detail_samples WHERE ts < ?", (cutoff,))
            connection.execute("DELETE FROM traffic_flow_samples WHERE ts < ?", (cutoff,))
            connection.execute("DELETE FROM connection_sessions WHERE last_seen_at < ?", (connection_cutoff,))
            connection.execute("DELETE FROM traffic_detail_daily_rollups WHERE day_start < ?", (day_start - 400 * 86400,))
            connection.execute("DELETE FROM traffic_flow_daily_rollups WHERE day_start < ?", (day_start - 400 * 86400,))

    def visible_connections(self, user: dict[str, Any]) -> list[dict[str, Any]]:
        allowed = _readable_device_scope(user)
        rows = [row for row in self.connections if not _is_infrastructure_source(str(row["sourceIP"]))]
        if allowed is None:
            return rows
        return [row for row in rows if row["sourceIP"] in allowed]

    def visible_devices(self, user: dict[str, Any]) -> list[dict[str, Any]]:
        allowed = _readable_device_scope(user)
        if allowed is None:
            return [row for row in self.devices if not _is_infrastructure_source(str(row["ip"]))]
        return [row for row in self.devices if row["ip"] in allowed and not _is_infrastructure_source(str(row["ip"]))]

    def dashboard(self, user: dict[str, Any], timeline_range: str = "live") -> dict[str, Any]:
        connections = self.visible_connections(user)
        allowed = _readable_device_scope(user)

        def scoped_where(start: int, end: int | None = None) -> tuple[str, list[Any]]:
            conditions = ["ts >= ?"]
            parameters: list[Any] = [start]
            if end is not None:
                conditions.append("ts < ?")
                parameters.append(end)
            if allowed is not None:
                if not allowed:
                    conditions.append("1 = 0")
                else:
                    placeholders = ",".join("?" for _ in allowed)
                    conditions.append(f"device IN ({placeholders})")
                    parameters.extend(sorted(allowed))
            return " AND ".join(conditions), parameters

        def rollup_where(start: int, end: int | None = None) -> tuple[str, list[Any]]:
            conditions = ["day_start >= ?"]
            parameters: list[Any] = [start]
            if end is not None:
                conditions.append("day_start < ?")
                parameters.append(end)
            if allowed is not None:
                if not allowed:
                    conditions.append("1 = 0")
                else:
                    placeholders = ",".join("?" for _ in allowed)
                    conditions.append(f"device IN ({placeholders})")
                    parameters.extend(sorted(allowed))
            return " AND ".join(conditions), parameters

        now = int(time.time())
        timeline_start, _, bucket_seconds, time_format = _range_window(timeline_range, now)
        scope_key = None if allowed is None else tuple(sorted(allowed))
        cache_key = (timeline_range, scope_key)
        cached: dict[str, Any] | None = None
        with self._dashboard_cache_lock:
            cached_entry = self._dashboard_cache.get(cache_key)
            if cached_entry and time.monotonic() - cached_entry[0] < 30:
                cached = cached_entry[1]
            if cached is None:
                month_start = _calendar_start("month", now)
                previous_month_start = _calendar_start("month", month_start - 1)
                today_start = _calendar_start("day", now)
                yesterday_start = _calendar_start("day", today_start - 1)
                month_where, month_params = rollup_where(month_start)
                previous_month_where, previous_month_params = rollup_where(previous_month_start, month_start)
                today_where, today_params = rollup_where(today_start)
                yesterday_where, yesterday_params = rollup_where(yesterday_start, today_start)
                timeline_where, timeline_params = scoped_where(timeline_start)
                with _db() as connection:
                    cached = {
                        "current_total": connection.execute(f"SELECT COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_daily_rollups WHERE {month_where}", month_params).fetchone()["total"],
                        "previous_total": connection.execute(f"SELECT COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_daily_rollups WHERE {previous_month_where}", previous_month_params).fetchone()["total"],
                        "today_total": connection.execute(f"SELECT COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_daily_rollups WHERE {today_where}", today_params).fetchone()["total"],
                        "yesterday_total": connection.execute(f"SELECT COALESCE(SUM(up_bytes + down_bytes), 0) total FROM traffic_daily_rollups WHERE {yesterday_where}", yesterday_params).fetchone()["total"],
                        "device_rows": [dict(row) for row in connection.execute(
                            f"SELECT device,SUM(up_bytes + down_bytes) total FROM traffic_daily_rollups WHERE {month_where} AND device != 'unknown' GROUP BY device ORDER BY total DESC",
                            month_params,
                        ).fetchall()],
                        "exit_rows": [dict(row) for row in connection.execute(
                            f"SELECT chain,SUM(up_bytes + down_bytes) total FROM traffic_flow_daily_rollups WHERE {month_where} GROUP BY chain ORDER BY total DESC",
                            month_params,
                        ).fetchall()],
                    }
                    if timeline_range == "month":
                        month_timeline_where, month_timeline_params = rollup_where(timeline_start)
                        rows = connection.execute(
                            f"SELECT day_start bucket,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_daily_rollups WHERE {month_timeline_where} GROUP BY day_start ORDER BY day_start",
                            month_timeline_params,
                        ).fetchall()
                    else:
                        rows = connection.execute(
                            f"SELECT (ts / ?) * ? bucket,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_samples WHERE {timeline_where} GROUP BY bucket ORDER BY bucket",
                            [bucket_seconds, bucket_seconds, *timeline_params],
                        ).fetchall()
                    cached["timeline_rows"] = [dict(row) for row in rows]
                if len(self._dashboard_cache) >= 64:
                    oldest = min(self._dashboard_cache, key=lambda item: self._dashboard_cache[item][0])
                    self._dashboard_cache.pop(oldest, None)
                self._dashboard_cache[cache_key] = (time.monotonic(), cached)

        current_total = int(cached["current_total"])
        previous_total = int(cached["previous_total"])
        today_total = int(cached["today_total"])
        yesterday_total = int(cached["yesterday_total"])
        device_rows = cached["device_rows"]
        exit_rows = cached["exit_rows"]
        timeline_rows = cached["timeline_rows"]

        aliases = _aliases()
        devices_by_ip = {row["ip"]: dict(row) for row in self.visible_devices(user)}
        for row in device_rows:
            ip = str(row["device"])
            if _is_infrastructure_source(ip):
                continue
            device = devices_by_ip.setdefault(ip, {"ip": ip, "name": aliases.get(ip, ip), "active": 0, "up": 0, "down": 0, "total": 0})
            device["total"] = int(row["total"] or 0)
        devices = sorted(devices_by_ip.values(), key=lambda item: (item.get("total", 0), item.get("up", 0) + item.get("down", 0)), reverse=True)

        chains = _exclusive_exit_usage(exit_rows, int(current_total))
        timeline = _traffic_timeline(timeline_rows, time_format)
        timeline_summary = _traffic_summary(timeline_rows)
        month_change = round((int(current_total) / int(previous_total) - 1) * 100, 1) if previous_total else 0
        day_change = round((int(today_total) / int(yesterday_total) - 1) * 100, 1) if yesterday_total else 0
        uptime = int(time.monotonic() - self.started)
        return {
            "status": {
                "online": self.online,
                "version": self.version,
                "uptime": f"{uptime // 86400} 天 {uptime % 86400 // 3600} 小时",
                "health": health_monitor.gateway_snapshot(),
            },
            "totals": {"active": len(connections), "upRate": round(sum(row["upRate"] for row in connections)), "downRate": round(sum(row["downRate"] for row in connections)), "month": int(current_total), "previousMonth": int(previous_total), "monthChange": month_change, "today": int(today_total), "dayChange": day_change},
            "timeline": timeline,
            "timelineRange": timeline_range,
            "timelineBucketSeconds": bucket_seconds,
            "timelineSummary": timeline_summary,
            "devices": devices,
            "chains": chains,
            "connections": connections,
        }


collector = TrafficCollector()


def _readable_device_scope(user: dict[str, Any]) -> set[str] | None:
    """Resolve the filter for read-only observability data.

    Viewers without an explicit device list receive the global read-only view;
    a non-empty list narrows that view. Writes remain guarded by ``admin_user``.
    """
    if user.get("role") == "admin":
        return None
    configured = {str(address).strip() for address in user.get("allowedDevices") or [] if str(address).strip()}
    return configured or None


def _device_access_type(address: str) -> str:
    """Classify the source address without relying on a currently open connection."""
    try:
        source = ipaddress.ip_address(address)
        network = ipaddress.ip_network(settings.lan_network, strict=False)
    except ValueError:
        return "unknown"
    return "gateway" if source in network else "proxy"


def _known_devices(user: dict[str, Any]) -> list[dict[str, Any]]:
    """Merge live sources with the retained audit inventory, respecting user scope."""
    allowed = _readable_device_scope(user)
    aliases = _aliases()
    if allowed is not None and not allowed:
        return []

    conditions = ["device != 'unknown'"]
    values: list[Any] = []
    if allowed is not None:
        placeholders = ",".join("?" for _ in allowed)
        conditions.append(f"device IN ({placeholders})")
        values.extend(sorted(allowed))
    with _db() as connection:
        rows = connection.execute(
            f"""
            SELECT device, MIN(day_start) first_seen, MAX(day_start) last_seen,
                   SUM(up_bytes + down_bytes) historical_total, MAX(active_peak) max_active
            FROM traffic_daily_rollups
            WHERE {' AND '.join(conditions)}
            GROUP BY device
            ORDER BY last_seen DESC
            """,
            values,
        ).fetchall()

    live_devices = collector.visible_devices(user)
    inventory = {str(row["ip"]): dict(row) for row in live_devices}
    now = int(time.time())
    for device in inventory.values():
        device["lastSeen"] = now

    for row in rows:
        address = str(row["device"])
        if _is_infrastructure_source(address):
            continue
        device = inventory.setdefault(
            address,
            {"ip": address, "name": aliases.get(address, address), "active": 0, "up": 0, "down": 0, "total": 0},
        )
        device.update(
            {
                "firstSeen": int(row["first_seen"]),
                "lastSeen": max(int(device.get("lastSeen") or 0), int(row["last_seen"])),
                "historicalTotal": int(row["historical_total"] or 0),
                "maxActive": int(row["max_active"] or 0),
            }
        )

    configured = aliases.keys() if allowed is None else allowed
    for address in configured:
        if _is_infrastructure_source(address):
            continue
        inventory.setdefault(
            address,
            {"ip": address, "name": aliases.get(address, address), "active": 0, "up": 0, "down": 0, "total": 0, "lastSeen": None},
        )
    for address, device in inventory.items():
        device["name"] = aliases.get(address, device.get("name") or address)
        device["sourceType"] = _device_access_type(address)
    return sorted(inventory.values(), key=lambda item: (int(item.get("active") or 0) > 0, int(item.get("lastSeen") or 0)), reverse=True)


def _runtime_exit_name(raw_chain: str | list[Any] | None) -> str:
    if isinstance(raw_chain, list):
        chain = [str(item) for item in raw_chain]
    else:
        try:
            parsed = json.loads(str(raw_chain or "[]"))
            chain = [str(item) for item in parsed] if isinstance(parsed, list) else [str(raw_chain or "")]
        except (json.JSONDecodeError, TypeError):
            chain = [str(raw_chain or "")]
    cleaned = [_clean_name(item) for item in chain if item]
    if "DIRECT" in cleaned:
        return "DIRECT"
    return cleaned[-1] if cleaned else "历史未细分"


def _gateway_runtime() -> dict[str, Any]:
    aliases = _aliases()
    with _db() as connection:
        access_rows = connection.execute(
            """
            SELECT device,SUM(up_bytes) up,SUM(down_bytes) down
            FROM traffic_daily_rollups GROUP BY device
            """
        ).fetchall()
        exit_rows = connection.execute(
            """
            SELECT chain,SUM(up_bytes) up,SUM(down_bytes) down
            FROM traffic_flow_daily_rollups GROUP BY chain
            """
        ).fetchall()
        peak_access_rows = connection.execute(
            """
            SELECT key AS device, peak_up_rate AS up_rate, peak_down_rate AS down_rate
            FROM runtime_peak_rates WHERE scope = 'device'
            """
        ).fetchall()
        peak_exit_rows = connection.execute(
            """
            SELECT key AS chain, peak_up_rate AS up_rate, peak_down_rate AS down_rate
            FROM runtime_peak_rates WHERE scope = 'exit'
            """
        ).fetchall()

    access: dict[str, dict[str, Any]] = {
        "gateway": {"id": "gateway", "name": "透明网关", "up": 0, "down": 0, "currentUpRate": 0, "currentDownRate": 0, "peakUpRate": 0, "peakDownRate": 0, "devices": set()},
        "proxy": {"id": "proxy", "name": "显式代理", "up": 0, "down": 0, "currentUpRate": 0, "currentDownRate": 0, "peakUpRate": 0, "peakDownRate": 0, "devices": set()},
        "unknown": {"id": "unknown", "name": "未识别来源", "up": 0, "down": 0, "currentUpRate": 0, "currentDownRate": 0, "peakUpRate": 0, "peakDownRate": 0, "devices": set()},
    }
    for row in access_rows:
        device = str(row["device"])
        source_type = "unknown" if device == "unknown" or _is_infrastructure_source(device) else _device_access_type(device)
        target = access[source_type]
        target["up"] += int(row["up"] or 0)
        target["down"] += int(row["down"] or 0)
        if device != "unknown" and not _is_infrastructure_source(device):
            target["devices"].add(aliases.get(device, device))
    for device in collector.devices:
        address = str(device.get("ip") or "")
        source_type = "unknown" if address == "unknown" or _is_infrastructure_source(address) else _device_access_type(address)
        access[source_type]["currentUpRate"] += round(float(device.get("up") or 0))
        access[source_type]["currentDownRate"] += round(float(device.get("down") or 0))
    for row in peak_access_rows:
        device = str(row["device"])
        source_type = "unknown" if device == "unknown" or _is_infrastructure_source(device) else _device_access_type(device)
        access[source_type]["peakUpRate"] = max(access[source_type]["peakUpRate"], round(float(row["up_rate"] or 0)))
        access[source_type]["peakDownRate"] = max(access[source_type]["peakDownRate"], round(float(row["down_rate"] or 0)))

    exits: dict[str, dict[str, Any]] = defaultdict(lambda: {"up": 0, "down": 0, "currentUpRate": 0, "currentDownRate": 0, "peakUpRate": 0, "peakDownRate": 0, "activeConnections": 0})
    for row in exit_rows:
        name = _runtime_exit_name(row["chain"])
        exits[name]["up"] += int(row["up"] or 0)
        exits[name]["down"] += int(row["down"] or 0)
    for connection in collector.connections:
        name = _runtime_exit_name(connection.get("chain"))
        exits[name]["currentUpRate"] += int(connection.get("upRate") or 0)
        exits[name]["currentDownRate"] += int(connection.get("downRate") or 0)
        exits[name]["activeConnections"] += 1
    for row in peak_exit_rows:
        name = _runtime_exit_name(row["chain"])
        exits[name]["peakUpRate"] = max(exits[name]["peakUpRate"], round(float(row["up_rate"] or 0)))
        exits[name]["peakDownRate"] = max(exits[name]["peakDownRate"], round(float(row["down_rate"] or 0)))

    access_items = []
    for item in access.values():
        item["devices"] = sorted(item["devices"])
        item["total"] = item["up"] + item["down"]
        if item["total"] or item["currentUpRate"] or item["currentDownRate"]:
            access_items.append(item)
    exit_items = []
    for name, item in exits.items():
        item.update({"name": name, "total": item["up"] + item["down"]})
        exit_items.append(item)
    exit_items.sort(key=lambda item: (item["total"], item["activeConnections"]), reverse=True)
    uptime = max(0, int(time.time()) - collector.started_at)
    return {
        "startedAt": collector.started_at,
        "uptimeSeconds": uptime,
        "online": collector.online,
        "version": collector.version,
        "health": health_monitor.gateway_snapshot(),
        "total": sum(item["total"] for item in access_items),
        "access": access_items,
        "exits": exit_items[:100],
        "activeExits": sum(1 for item in exit_items if item["activeConnections"]),
    }


def _gateway_events(level: str, query: str, limit: int, offset: int) -> dict[str, Any]:
    conditions: list[str] = []
    parameters: list[Any] = []
    if level != "all":
        conditions.append("level = ?")
        parameters.append(level)
    if query:
        conditions.append("(title LIKE ? OR message LIKE ? OR category LIKE ?)")
        needle = f"%{query[:100]}%"
        parameters.extend((needle, needle, needle))
    where = f"WHERE {' AND '.join(conditions)}" if conditions else ""
    with _db() as connection:
        count = int(connection.execute(f"SELECT COUNT(*) FROM gateway_events {where}", parameters).fetchone()[0])
        rows = connection.execute(
            f"SELECT id,level,category,title,message,detail_json,created_at FROM gateway_events {where} ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?",
            [*parameters, limit, offset],
        ).fetchall()
    return {
        "events": [
            {
                "id": int(row["id"]), "level": str(row["level"]), "category": str(row["category"]),
                "title": str(row["title"]), "message": str(row["message"]),
                "detail": json.loads(row["detail_json"] or "{}"), "createdAt": int(row["created_at"]),
            }
            for row in rows
        ],
        "total": count,
        "retentionDays": settings.event_retention_days,
    }


def _config_group_order() -> list[str]:
    try:
        payload = yaml.safe_load(settings.config_path.read_text()) or {}
        return [str(group.get("name")) for group in payload.get("proxy-groups", []) if group.get("name")]
    except (OSError, yaml.YAMLError):
        return []


REGIONS = ("美国", "香港", "日本", "台湾", "新加坡", "狮城", "英国")


def _proxy_available(proxy_map: dict[str, Any], name: str, visited: frozenset[str] = frozenset()) -> bool:
    if name in visited or name in {"REJECT", "REJECT-DROP"}:
        return False
    proxy = proxy_map.get(name) or {}
    if proxy.get("type") in {"Reject", "RejectDrop"} or proxy.get("alive") is False:
        return False
    members = proxy.get("all")
    if isinstance(members, list):
        return any(_proxy_available(proxy_map, str(member), visited | {name}) for member in members)
    return bool(proxy) or name == "DIRECT"


async def strategy_payload() -> dict[str, Any]:
    payload = await mihomo.get("/proxies")
    proxy_map = payload.get("proxies") or {}
    groups = {name: data for name, data in proxy_map.items() if isinstance(data.get("all"), list)}
    config_order = _config_group_order()
    order = [name for name in config_order if name in groups] + [name for name in groups if name not in config_order]

    def latest_delay(name: str, visited: set[str] | None = None) -> int | None:
        visited = set(visited or ())
        if name in visited:
            return None
        visited.add(name)
        proxy = proxy_map.get(name) or {}
        history = proxy.get("history") or []
        measured = next((int(item["delay"]) for item in reversed(history) if item.get("delay")), None)
        if measured:
            return measured
        selected = proxy.get("now")
        if selected:
            return latest_delay(str(selected), visited)
        candidates = [latest_delay(str(item), visited) for item in (proxy.get("all") or [])]
        available = [delay for delay in candidates if delay]
        return min(available) if available else None

    def delay_level(delay: int | None, alive: bool) -> str:
        if not alive or not delay:
            return "unavailable"
        if delay < 400:
            return "good"
        if delay < 800:
            return "fair"
        return "slow"

    def display_delays(name: str, visited: set[str] | None = None) -> list[int]:
        visited = set(visited or ())
        if name in visited:
            return []
        visited.add(name)
        proxy = proxy_map.get(name) or {}
        if proxy.get("type") == "LoadBalance":
            values = [latest_delay(str(item)) for item in (proxy.get("all") or [])]
            return [value for value in values if value]
        selected = proxy.get("now")
        if selected:
            return display_delays(str(selected), visited)
        measured = latest_delay(name)
        return [measured] if measured else []

    def member_record(member_name: str, selected: str) -> dict[str, Any]:
        proxy = proxy_map.get(member_name) or {}
        alive = _proxy_available(proxy_map, member_name)
        delay = latest_delay(member_name)
        return {
            "id": member_name,
            "name": "无可用节点（REJECT）" if member_name == "REJECT" else _display_node_name(member_name),
            "alive": alive,
            "selected": member_name == selected,
            "delayMs": delay,
            "delay": "不可用" if not alive else f"{delay} ms" if delay else "待测速",
            "delayLevel": delay_level(delay, alive),
        }

    def group_record(name: str) -> dict[str, Any]:
        group = groups[name]
        group_type = str(group.get("type") or "")
        selectable = group_type == "Selector"
        mode_label = {
            "Selector": "手动选择",
            "Smart": "智能选路",
            "URLTest": "自动测速",
            "LoadBalance": "自动均衡",
            "Fallback": "故障转移",
        }.get(group_type, group_type or "自动策略")
        if group_type != "Smart" and name.endswith("智能"):
            mode_label = "智能选路"
        now = str(group.get("now") or "自动均衡")
        members = [member_record(str(item), now) for item in group.get("all", [])]
        delay_values = display_delays(name)
        delay = min(delay_values) if delay_values else None
        delay_ceiling = max(delay_values) if delay_values else None
        delay_copy = f"{delay}–{delay_ceiling} ms" if delay and delay_ceiling and delay != delay_ceiling else f"{delay} ms" if delay else "待测速"
        available = sum(1 for member in members if member["alive"])
        return {"id": name, "name": _display_name(name), "type": group_type, "typeLabel": "地区策略" if any(region in name for region in REGIONS) else "入口策略", "modeLabel": mode_label, "selectable": selectable, "now": _display_node_name(now), "nowId": now, "delayMs": delay, "delay": delay_copy, "delayLevel": delay_level(delay_ceiling, available > 0), "health": {"available": available, "total": len(members)}, "members": members, "children": []}

    top_names: list[str] = []
    for keyword in ("节点选择", "手动切换", "手动选择"):
        match = next((name for name in order if keyword in name), None)
        if match and match not in top_names:
            top_names.append(match)
    for region in REGIONS:
        parent = next((name for name in order if region in name and not any(suffix in name for suffix in ("最佳", "智能", "均衡"))), None)
        if parent and parent not in top_names:
            top_names.append(parent)
        if len(top_names) >= 7:
            break

    primary = []
    consumed = set(top_names)
    for name in top_names:
        record = group_record(name)
        if "手动" in name:
            record["typeLabel"] = "手动指定"
        region = next((item for item in REGIONS if item in name), None)
        if region:
            children = [child for child in order if child != name and region in child and any(suffix in child for suffix in ("最佳", "智能", "均衡"))]
            record["children"] = [group_record(child) for child in children]
            consumed.update(children)
        primary.append(record)
    secondary = [group_record(name) for name in order if name not in consumed and name != "GLOBAL"]
    return {"primary": primary, "secondary": secondary, "secondaryCount": len(secondary)}


def _usage_flow(device_name: str, rows: list[Any]) -> dict[str, Any]:
    """Build a 4-stage Sankey (来源设备 -> 命中规则 -> 策略组 -> 出口节点) from accumulated bytes.

    Normalizing every path to exactly 4 stages prevents leaf exits (such as DIRECT
    or the same proxy node) from duplicating across multiple horizontal columns and
    keeps every column aligned with the 4 column headers in DeviceAnalysisPage.
    """
    node_indexes: dict[tuple[int, str], int] = {}
    nodes: list[dict[str, Any]] = []
    links: dict[tuple[int, int], int] = defaultdict(int)

    def node(stage: int, name: str) -> int:
        key = (stage, name)
        if key not in node_indexes:
            node_indexes[key] = len(nodes)
            nodes.append({"name": name, "stage": stage})
        return node_indexes[key]

    parsed_rows: list[tuple[str, str, str, int]] = []
    rule_totals: dict[str, int] = defaultdict(int)
    for row in rows:
        value = int(row["up"] or 0) + int(row["down"] or 0)
        if value <= 0:
            continue
        try:
            chain = json.loads(str(row["chain"]))
        except (json.JSONDecodeError, TypeError):
            chain = [str(row["chain"])]
        if not isinstance(chain, list) or not chain:
            chain = ["DIRECT"]
        chain_labels = [str(item or "未知策略") for item in chain if str(item or "").strip()] or ["DIRECT"]
        rule_label = str(row["rule"] or "未命名规则")
        exit_label = chain_labels[-1]
        if len(chain_labels) >= 2:
            groups_only = chain_labels[:-1]
            # Pick the most informative policy group distinct from rule & exit when available.
            regional = [g for g in groups_only if g not in {rule_label, exit_label} and any(r in g for r in REGIONS)]
            distinct = [g for g in groups_only if g not in {rule_label, exit_label}]
            policy_label = regional[0] if regional else (distinct[0] if distinct else groups_only[0])
        else:
            policy_label = "直连" if exit_label == "DIRECT" else exit_label
        rule_totals[rule_label] += value
        parsed_rows.append((rule_label, policy_label, exit_label, value))

    # Keep top 9 rules by volume and fold long tail into "其他规则" so bottom labels never clip.
    top_rules = (
        {name for name, _ in sorted(rule_totals.items(), key=lambda item: item[1], reverse=True)[:9]}
        if len(rule_totals) > 10
        else set(rule_totals)
    )
    for rule_label, policy_label, exit_label, value in parsed_rows:
        display_rule = rule_label if rule_label in top_rules else "其他规则"
        stages = (device_name, display_rule, policy_label, exit_label)
        for stage, (left, right) in enumerate(zip(stages, stages[1:])):
            links[(node(stage, left), node(stage + 1, right))] += value

    if not links:
        links[(node(0, device_name), node(1, "暂无流量记录"))] = 1
    return {"nodes": nodes, "links": [{"source": source, "target": target, "value": value} for (source, target), value in links.items()], "empty": not rows}


def current_user(
    egresscope_session: str | None = Cookie(default=None),
    ssslab_session: str | None = Cookie(default=None),
) -> dict[str, Any]:
    user = auth.verify(egresscope_session or ssslab_session)
    if not user:
        raise HTTPException(status_code=401, detail="请先登录")
    return user


def admin_user(user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    if user["role"] != "admin":
        raise HTTPException(status_code=403, detail="只有管理员可以执行此操作")
    return user


async def _subscription_refresh_loop() -> None:
    while True:
        await asyncio.sleep(60)
        for subscription_id in await asyncio.to_thread(subscriptions.due):
            try:
                item = await subscriptions.refresh(subscription_id)
                if item["gatewayEnabled"] or await asyncio.to_thread(combos.contains_in_gateway, subscription_id):
                    await rule_workspace.apply()
            except Exception:
                logger.exception("scheduled subscription refresh failed", extra={"subscription_id": subscription_id})


def _active_subscription_ids() -> set[str]:
    """当前在 mihomo 中生效的订阅 id 集合（支持多订阅混合节点池或兼容旧版活动组合）。"""
    ids = subscriptions.gateway_ids()
    if ids:
        return set(ids)
    active_combo = combos.gateway_combo()
    if active_combo is not None:
        return set(ComboStore._parse_sub_ids(active_combo["subscription_ids"]))
    return set()


def _check_db_health() -> bool:
    try:
        with _db() as connection:
            connection.execute("SELECT 1").fetchone()
        return True
    except sqlite3.Error:
        return False


def _active_subscription_node_map() -> tuple[str | None, str | None, dict[str, list[str]]]:
    """Return (source_name, source_kind, {subscription_id: [mihomo_leaf_names]}) for active gateway source."""
    _, by_sub, valid_rows = subscriptions.resolve_gateway_nodes()
    if valid_rows:
        if len(valid_rows) >= 2:
            return f"混合池 · {len(valid_rows)} 个订阅", "pool", by_sub
        return str(valid_rows[0]["name"]), "subscription", by_sub
    active_combo = combos.gateway_combo()
    if active_combo is not None:
        _, by_sub = combos.resolve_nodes(str(active_combo["id"]))
        return f"组合 · {active_combo['name']}", "combo", by_sub
    return None, None, {}


health_monitor = HealthMonitor(
    mihomo=mihomo,
    collector=collector,
    db_check_fn=_check_db_health,
    active_mapping_fn=_active_subscription_node_map,
)


async def _gateway_health_loop() -> None:
    """Periodically probe Mihomo core, direct egress, and active proxy exit."""
    await asyncio.sleep(2)
    while True:
        try:
            await health_monitor.probe_gateway()
        except asyncio.CancelledError:
            raise
        except Exception:
            logger.exception("gateway health probe failed")
        await asyncio.sleep(60)


async def _subscription_health_monitor() -> None:
    """定时测活当前网关激活订阅的真实节点，并在连续两轮全部失效时记录告警。"""
    dead_streak: dict[str, int] = {}
    await asyncio.sleep(8)
    while True:
        try:
            results = await health_monitor.probe_active_subscriptions()
            if results:
                with _db() as connection:
                    name_rows = connection.execute(
                        "SELECT id, name FROM subscriptions WHERE id IN ({})".format(
                            ",".join("?" for _ in results)
                        ),
                        tuple(results.keys()),
                    ).fetchall()
                names = {str(row["id"]): str(row["name"]) for row in name_rows}
                for sub_id, probe in results.items():
                    tested = int(probe.get("testedNodes") or 0)
                    alive = int(probe.get("aliveNodes") or 0)
                    if tested > 0 and alive == 0:
                        dead_streak[sub_id] = dead_streak.get(sub_id, 0) + 1
                        if dead_streak[sub_id] >= 2:
                            sub_name = names.get(sub_id, sub_id)
                            await asyncio.to_thread(
                                _record_gateway_event,
                                "warning",
                                "subscription",
                                "订阅节点疑似批量失效",
                                f"订阅「{sub_name}」的 {tested} 个节点连续两轮全部超时，上游可能已更新配置，请重新获取订阅链接。",
                                {"subscriptionId": sub_id, "nodeCount": tested},
                                event_key=f"sub:{sub_id}:all-dead:{int(time.time()) // 3600}",
                            )
                    else:
                        dead_streak[sub_id] = 0
        except asyncio.CancelledError:
            raise
        except Exception:
            logger.exception("subscription liveness probe failed")
        await asyncio.sleep(300)


def _mihomo_log_event(level: str, message: str) -> tuple[str, str] | None:
    lowered = message.casefold()
    meaningful = (
        "connection refused", "timeout", "timed out", "network is unreachable", "no route to host",
        "dns", "tun", "interface", "failed", "failure", "error", "fallback", "proxy changed",
    )
    normalized = "error" if level.casefold() == "error" else "warning" if level.casefold() in {"warning", "warn"} else "info"
    if normalized == "info" and not any(token in lowered for token in meaningful):
        return None
    if "connection refused" in lowered or "no route to host" in lowered or "network is unreachable" in lowered:
        title = "节点连接失败"
    elif "timeout" in lowered or "timed out" in lowered:
        title = "节点连接超时"
    elif "dns" in lowered:
        title = "DNS 状态变化"
    elif "tun" in lowered or "interface" in lowered:
        title = "网络接口状态变化"
    else:
        title = "mihomo 运行告警" if normalized != "info" else "mihomo 运行事件"
    return normalized, title


async def _mihomo_event_loop() -> None:
    parsed = urlparse(settings.controller_url)
    scheme = "wss" if parsed.scheme == "https" else "ws"
    path = parsed.path.rstrip("/")
    endpoint = f"{scheme}://{parsed.netloc}{path}/logs?level=info"
    headers = {"Authorization": f"Bearer {settings.controller_secret}"} if settings.controller_secret else None
    while True:
        try:
            async with websockets.connect(endpoint, additional_headers=headers, open_timeout=8, close_timeout=5, ping_interval=20) as socket:
                async for raw in socket:
                    try:
                        payload = json.loads(raw)
                    except (json.JSONDecodeError, TypeError):
                        continue
                    level = str(payload.get("type") or "info")
                    message = str(payload.get("payload") or "").strip()
                    classified = _mihomo_log_event(level, message)
                    if not message or not classified:
                        continue
                    normalized, title = classified
                    digest = hashlib.sha256(f"{normalized}:{message}".encode()).hexdigest()[:16]
                    await asyncio.to_thread(
                        _record_gateway_event,
                        normalized,
                        "mihomo",
                        title,
                        message,
                        {},
                        f"mihomo:{digest}:{int(time.time()) // 30}",
                    )
        except asyncio.CancelledError:
            raise
        except Exception:
            logger.debug("mihomo event stream disconnected", exc_info=True)
            await asyncio.sleep(5)


async def _ensure_default_mmdb() -> None:
    """启动时若离线地区库缺失，从默认源（jsDelivr 的 GeoLite2-City）后台下载，不阻塞启动。"""
    path = Path(_mmdb_managed_path)
    if path.exists() and path.stat().st_size > 0:
        return
    try:
        info = await asyncio.to_thread(install_mmdb_from_url, settings.geoip_mmdb_url, _mmdb_managed_path)
        geoip_resolver.reload()
        await asyncio.to_thread(
            _record_gateway_event, "info", "system", "GeoIP 地区库已自动下载",
            "启动时检测到离线库缺失，已从默认源安装。", {"size": info.get("size", 0)},
        )
    except Exception as exc:
        logger.warning("默认 GeoIP 库下载失败，回退在线解析：%s", exc)


async def _ensure_g94_runtime() -> None:
    """启动时若已配置 G94 Mantle 节点或隧道，自动拉起 mantle-core 与 nexusd。"""
    try:
        raw = await asyncio.to_thread(g94_store.get_raw)
        if raw["enabled"] or raw["mantleNodes"]:
            await g94_supervisor.sync()
    except Exception as exc:
        logger.warning("G94 启动恢复失败：%s", exc)


@asynccontextmanager
async def lifespan(_: FastAPI):
    if not settings.controller_secret and not settings.allow_insecure_controller:
        raise RuntimeError("MIHOMO_CONTROLLER_SECRET is required; set MIHOMO_ALLOW_INSECURE_CONTROLLER=true only for isolated development")
    auth.initialize()
    await asyncio.to_thread(collector.initialize)
    await mihomo.start()
    task = asyncio.create_task(collector.run())
    g94_task = asyncio.create_task(_ensure_g94_runtime())
    managed_config_task = asyncio.create_task(rule_workspace.prepare_managed_config())
    subscription_task = asyncio.create_task(_subscription_refresh_loop())
    event_task = asyncio.create_task(_mihomo_event_loop())
    mmdb_task = asyncio.create_task(_ensure_default_mmdb())
    gateway_health_task = asyncio.create_task(_gateway_health_loop())
    subscription_health_task = asyncio.create_task(_subscription_health_monitor())
    await asyncio.to_thread(_record_gateway_event, "info", "system", "Egresscope 已启动", "运行统计与事件采集已开始。", {"version": "0.2.0"})
    try:
        yield
    finally:
        collector.stop()
        await task
        g94_task.cancel()
        subscription_task.cancel()
        event_task.cancel()
        mmdb_task.cancel()
        gateway_health_task.cancel()
        subscription_health_task.cancel()
        if not managed_config_task.done():
            managed_config_task.cancel()
        await asyncio.gather(g94_task, managed_config_task, subscription_task, event_task, mmdb_task, gateway_health_task, subscription_health_task, return_exceptions=True)
        await g94_supervisor.close()
        await asyncio.to_thread(_record_gateway_event, "info", "system", "Egresscope 已停止", "事件采集已安全结束。")
        await mihomo.close()


app = FastAPI(title="Egresscope API", version="0.2.0", lifespan=lifespan)


@app.middleware("http")
async def observe_slow_requests(request: Request, call_next: Any) -> Response:
    """Log slow control-plane calls without exposing delivery tokens."""
    started = time.perf_counter()
    response = await call_next(request)
    elapsed_ms = (time.perf_counter() - started) * 1000
    response.headers["Server-Timing"] = f"app;dur={elapsed_ms:.1f}"
    if elapsed_ms >= 1000:
        path = request.url.path
        safe_path = "/sub/<redacted>" if path.startswith("/sub/") else path
        logger.warning(
            "slow request method=%s path=%s status=%s duration_ms=%.1f",
            request.method,
            safe_path,
            response.status_code,
            elapsed_ms,
        )
    return response


@app.get("/health/live")
async def liveness() -> dict[str, str]:
    return {"status": "ok"}


@app.get("/health")
@app.get("/health/ready")
async def readiness(response: Response) -> dict[str, Any]:
    database_ok = True
    try:
        with _db() as connection:
            connection.execute("SELECT 1").fetchone()
    except sqlite3.Error:
        database_ok = False
    ready = collector.online and database_ok
    if not ready:
        response.status_code = 503
    return {"status": "ok" if ready else "unavailable", "mihomo": collector.online, "database": database_ok}


@app.get("/api/auth/session")
async def session(
    egresscope_session: str | None = Cookie(default=None),
    ssslab_session: str | None = Cookie(default=None),
) -> dict[str, Any]:
    return {"required": True, "user": auth.verify(egresscope_session or ssslab_session)}


@app.post("/api/auth/login")
async def login(request: Request, credentials: LoginRequest, response: Response) -> dict[str, Any]:
    client_ip = request.client.host if request.client else "unknown"
    rate_key = f"{client_ip}:{credentials.username.strip().casefold()}"
    retry_after = login_limiter.check(rate_key)
    if retry_after:
        raise HTTPException(status_code=429, detail="登录尝试过于频繁，请稍后再试", headers={"Retry-After": str(retry_after)})
    user = await asyncio.to_thread(auth.authenticate, credentials.username, credentials.password)
    if not user:
        login_limiter.failure(rate_key)
        await asyncio.sleep(.25)
        raise HTTPException(status_code=401, detail="用户名或密码不正确")
    login_limiter.success(rate_key)
    response.set_cookie("egresscope_session", auth.token(user), httponly=True, secure=settings.secure_cookie, samesite="strict", max_age=12 * 3600, path="/")
    return {"user": user}


@app.post("/api/auth/logout")
async def logout(response: Response) -> dict[str, bool]:
    response.delete_cookie("egresscope_session", path="/")
    response.delete_cookie("ssslab_session", path="/")
    return {"ok": True}


@app.post("/api/auth/change-password")
async def change_password(
    request: ChangePasswordRequest,
    response: Response,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    rate_key = f"password:{user['id']}"
    retry_after = password_change_limiter.check(rate_key)
    if retry_after:
        raise HTTPException(status_code=429, detail="密码验证失败次数过多，请稍后再试", headers={"Retry-After": str(retry_after)})
    try:
        updated = await asyncio.to_thread(auth.change_password, user["id"], request.currentPassword, request.newPassword)
    except ValueError as exc:
        if str(exc) == "当前密码不正确":
            password_change_limiter.failure(rate_key)
            await asyncio.sleep(.25)
            raise HTTPException(status_code=401, detail=str(exc)) from exc
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    password_change_limiter.success(rate_key)
    response.set_cookie("egresscope_session", auth.token(updated), httponly=True, secure=settings.secure_cookie, samesite="strict", max_age=12 * 3600, path="/")
    response.delete_cookie("ssslab_session", path="/")
    return {"user": updated}


@app.get("/api/users")
async def users(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    return {"users": await asyncio.to_thread(auth.list_users)}


@app.post("/api/users", status_code=201)
async def create_user(request: CreateUserRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        user = await asyncio.to_thread(auth.create_user, request.username, request.password, request.role, request.allowedDevices)
        return {"user": user}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.patch("/api/users/{user_id}")
async def update_user(user_id: int, request: UpdateUserRequest, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    if user_id == admin["id"] and request.role == "viewer":
        raise HTTPException(status_code=409, detail="不能降低当前登录管理员自己的权限")
    try:
        user = await asyncio.to_thread(auth.update_user, user_id, request.role, request.allowedDevices, request.password)
        return {"user": user}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/api/ai/settings")
async def get_ai_settings(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    del admin
    return {"settings": await asyncio.to_thread(ai_settings.get)}


@app.put("/api/ai/settings")
async def update_ai_settings(
    request: AISettingsRequest,
    admin: dict[str, Any] = Depends(admin_user),
) -> dict[str, Any]:
    try:
        result = await asyncio.to_thread(
            ai_settings.update,
            request.provider,
            request.model,
            request.apiKey,
            request.clearApiKey,
        )
        await asyncio.to_thread(
            _record_audit,
            admin["id"],
            "update",
            "ai_settings",
            request.provider,
            "ok",
            {"provider": request.provider, "model": request.model, "apiKeyChanged": request.apiKey is not None or request.clearApiKey},
        )
        return {"settings": result}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/api/traffic-anomalies")
async def traffic_anomaly_status(
    limit: int = Query(default=50, ge=1, le=200),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    allowed = _readable_device_scope(user)
    result = await asyncio.to_thread(traffic_anomalies.list_actions, allowed_devices=allowed, limit=limit)
    settings_payload = await asyncio.to_thread(traffic_anomalies.get_settings)
    if user.get("role") != "admin":
        settings_payload = {key: value for key, value in settings_payload.items() if key != "protectedTargets"}
    ai = await asyncio.to_thread(ai_settings.get)
    result["settings"] = settings_payload
    result["ai"] = {
        "configured": ai["apiKeyConfigured"],
        "providerLabel": ai["providerLabel"],
        "model": ai["model"],
    }
    result["canManage"] = user.get("role") == "admin"
    return result


@app.put("/api/traffic-anomalies/settings")
async def update_traffic_anomaly_settings(
    request: TrafficAnomalySettingsRequest,
    admin: dict[str, Any] = Depends(admin_user),
) -> dict[str, Any]:
    try:
        payload = await asyncio.to_thread(traffic_anomalies.update_settings, request.model_dump())
        await asyncio.to_thread(
            _record_audit,
            admin["id"],
            "update",
            "traffic_anomaly_settings",
            "1",
            "ok",
            {
                "enabled": payload["enabled"],
                "autonomous": payload["autonomous"],
                "thresholdBytes": payload["thresholdBytes"],
                "actionPolicy": payload["actionPolicy"],
            },
        )
        return {"settings": payload}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/traffic-anomalies/{action_id}/resolve")
async def resolve_traffic_anomaly(
    action_id: int,
    request: TrafficAnomalyResolveRequest,
    admin: dict[str, Any] = Depends(admin_user),
) -> dict[str, Any]:
    action = await asyncio.to_thread(traffic_anomalies.get_action, action_id)
    if action is None:
        raise HTTPException(status_code=404, detail="异常记录不存在")

    target = action["host"] or action["destinationIP"] or "未知目标"
    if request.decision == "dismiss":
        base_reason = action["reason"].strip()
        reason = base_reason if "已忽略" in base_reason else (f"{base_reason}（已忽略）" if base_reason else "管理员已忽略")
        await asyncio.to_thread(
            traffic_anomalies.complete,
            action_id,
            decision=action["decision"] if action["decision"] in {"block", "direct", "alert"} else "alert",
            reason=reason,
            status="skipped",
            rule_content=action.get("ruleContent") or "",
        )
        await asyncio.to_thread(
            _record_audit,
            admin["id"],
            "dismiss",
            "traffic_anomaly",
            str(action_id),
            "ok",
            {"device": action["device"], "target": target},
        )
        updated = await asyncio.to_thread(traffic_anomalies.get_action, action_id)
        return {"action": updated, "closedConnections": 0}

    anomaly_settings = await asyncio.to_thread(traffic_anomalies.get_settings)
    if is_protected_target(action["host"], action["destinationIP"], anomaly_settings.get("protectedTargets") or []):
        raise HTTPException(status_code=422, detail="受保护目标不允许自动写入直连或阻断规则")

    try:
        rule_content = target_rule(action, request.decision)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc

    summary = await asyncio.to_thread(rule_workspace.summary)
    existing = next(
        (
            item for item in summary.get("customRules") or []
            if str(item.get("content") or "").casefold() == rule_content.casefold() and item.get("enabled", True)
        ),
        None,
    )
    if existing is None:
        await asyncio.to_thread(
            rule_workspace.add_custom_rule,
            rule_content,
            "before",
            f"异常处置：{action['device']} · {target}",
        )
        try:
            await rule_workspace.apply()
        except httpx.HTTPError as exc:
            raise HTTPException(status_code=502, detail="写入规则后网关重载失败") from exc

    norm_target = normalized_target(action["host"], action["destinationIP"])
    active_ids = [
        str(row["id"])
        for row in collector.connections
        if row.get("id")
        and row.get("sourceIP") == action["sourceIP"]
        and normalized_target(row.get("host") or "", row.get("destinationIP") or "") == norm_target
    ]
    if action.get("connectionId") and action["connectionId"] not in active_ids:
        if any(row.get("id") == action["connectionId"] for row in collector.connections):
            active_ids.append(action["connectionId"])
    closed = 0
    if active_ids:
        try:
            closed, _ = await mihomo.close_connections(active_ids)
        except Exception:
            logger.warning("closing connections during manual anomaly resolve failed", exc_info=True)

    action_label = "已手动改走直连" if request.decision == "direct" else "已手动阻断目标"
    base_reason = action["reason"].strip()
    reason = f"{base_reason}（{action_label}）" if base_reason else action_label
    await asyncio.to_thread(
        traffic_anomalies.complete,
        action_id,
        decision=request.decision,
        reason=reason,
        status="executed",
        rule_content=rule_content,
    )
    await asyncio.to_thread(
        _record_gateway_event,
        "info",
        "traffic-anomaly",
        "异常流量已人工处置",
        f"管理员对 {action['device']} → {target} 执行{_anomaly_decision_label(request.decision)}，规则：{rule_content}",
        {"actionId": action_id, "device": action["device"], "target": target, "rule": rule_content, "closedConnections": closed},
        f"traffic-anomaly:resolve:{action_id}:{int(time.time())}",
    )
    await asyncio.to_thread(
        _record_audit,
        admin["id"],
        "resolve",
        "traffic_anomaly",
        str(action_id),
        "ok",
        {"decision": request.decision, "target": target, "rule": rule_content, "closedConnections": closed},
    )
    updated = await asyncio.to_thread(traffic_anomalies.get_action, action_id)
    return {"action": updated, "closedConnections": closed}


@app.get("/api/subscriptions")
async def subscription_list(user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    result = await asyncio.to_thread(subscriptions.list, user)
    active_ids = await asyncio.to_thread(_active_subscription_ids)
    probes = health_monitor.all_subscription_probes()
    healthy_count = 0
    degraded_count = 0
    error_count = 0
    pending_count = 0
    for item in result["subscriptions"]:
        sub_health = evaluate_subscription_health(
            item,
            probes.get(str(item["id"])),
            active_in_gateway=str(item["id"]) in active_ids,
        )
        item["health"] = sub_health
        level = sub_health["level"]
        if level == "healthy":
            healthy_count += 1
        elif level == "degraded":
            degraded_count += 1
        elif level == "error":
            error_count += 1
        else:
            pending_count += 1
    result["summary"].update(
        {
            "healthyCount": healthy_count,
            "degradedCount": degraded_count,
            "errorCount": error_count,
            "pendingCount": pending_count,
        }
    )
    ai = await asyncio.to_thread(ai_settings.get)
    result["ai"] = {
        "provider": ai["provider"],
        "providerLabel": ai["providerLabel"],
        "model": ai["model"],
        "configured": ai["apiKeyConfigured"],
    }
    if user.get("role") == "admin":
        result["g94"] = await asyncio.to_thread(g94_supervisor.status)
        result["gatewayPool"] = await asyncio.to_thread(subscriptions.gateway_pool_summary)
    return result


@app.get("/api/g94")
async def get_g94_status(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    return {"g94": await asyncio.to_thread(g94_supervisor.status)}


@app.put("/api/g94")
async def update_g94_settings(request: G94SettingsRequest, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        api_base_url = await _validate_subscription_url(request.apiBaseUrl)
        sub_url: str | None = None
        if request.subscriptionUrl:
            sub_url = await _validate_subscription_url(request.subscriptionUrl)
        save_kwargs: dict[str, Any] = {
            "enabled": request.enabled,
            "tunnel_enabled": request.tunnelEnabled,
            "api_base_url": api_base_url,
            "gateway_url": request.gatewayUrl,
            "nexus_uuid": request.nexusUuid,
            "nexus_secret": request.nexusSecret if request.nexusSecret else None,
            "subscription_url": sub_url,
        }
        if not request.enabled:
            save_kwargs["mantle_nodes"] = []
        await asyncio.to_thread(g94_store.save, **save_kwargs)
        status = await g94_supervisor.sync()
        await asyncio.to_thread(_record_audit, admin["id"], "update", "g94_settings", "1")
        return {"g94": status}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/g94/bootstrap")
async def bootstrap_g94(request: G94BootstrapRequest, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        install_url = extract_install_script_url(request.installScriptUrl)
        validated_install_url = await _validate_subscription_url(install_url)
        script_bytes, _ = await _download_subscription(validated_install_url, user_agent="curl/8.5.0")
        parsed = parse_install_script(script_bytes.decode("utf-8-sig", "replace"))
        api_base_url = await _validate_subscription_url(parsed["api_base_url"])
        sub_url = await _validate_subscription_url(parsed["subscription_url"])

        existing = await asyncio.to_thread(g94_store.get_raw)
        sub_id = existing.get("subscriptionId") or ""
        sub_row = await asyncio.to_thread(subscriptions._row, sub_id) if sub_id else None
        if sub_row is None:
            with _db() as connection:
                matched = connection.execute(
                    "SELECT id FROM subscriptions WHERE url = ? OR name = ? ORDER BY created_at LIMIT 1",
                    (sub_url, request.name.strip()),
                ).fetchone()
            if matched:
                sub_id = str(matched["id"])
                await asyncio.to_thread(
                    subscriptions.update,
                    sub_id,
                    admin,
                    {"name": request.name.strip(), "url": sub_url, "interval": 3600, "enabled": True, "urlRepeatable": True},
                )
            else:
                sub_id = await asyncio.to_thread(
                    subscriptions.create,
                    admin,
                    request.name.strip(),
                    sub_url,
                    3600,
                    True,
                    True,
                )
        else:
            await asyncio.to_thread(
                subscriptions.update,
                sub_id,
                admin,
                {"name": request.name.strip(), "url": sub_url, "interval": 3600, "enabled": True, "urlRepeatable": True},
            )

        await asyncio.to_thread(
            g94_store.save,
            enabled=True,
            tunnel_enabled=request.tunnelEnabled,
            api_base_url=api_base_url,
            gateway_url=parsed["gateway_url"],
            nexus_uuid=parsed["nexus_uuid"],
            nexus_secret=parsed["nexus_secret"],
            subscription_url=sub_url,
            subscription_id=sub_id,
            last_error="",
        )
        subscription_item = await subscriptions.refresh(sub_id, admin)
        if request.activateGateway:
            await asyncio.to_thread(subscriptions.activate, sub_id)
            await rule_workspace.apply()
            subscription_item = await asyncio.to_thread(subscriptions.get, sub_id, admin)
        status = await g94_supervisor.sync()
        await asyncio.to_thread(
            _record_audit,
            admin["id"],
            "bootstrap",
            "g94_settings",
            sub_id,
            "ok",
            {"nexusUuid": parsed["nexus_uuid"], "mantleNodes": status["mantleNodeCount"]},
        )
        return {"g94": status, "subscription": subscription_item}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="同步 G94 节点配置到 mihomo 失败") from exc


@app.post("/api/g94/sync")
async def sync_g94(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        raw = await asyncio.to_thread(g94_store.get_raw)
        sub_id = raw.get("subscriptionId") or ""
        subscription_item = None
        if sub_id and await asyncio.to_thread(subscriptions._row, sub_id):
            subscription_item = await subscriptions.refresh(sub_id, admin)
            if subscription_item.get("gatewayEnabled"):
                await rule_workspace.apply()
        status = await g94_supervisor.sync()
        return {"g94": status, "subscription": subscription_item}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/subscriptions", status_code=201)
async def create_subscription(request: SubscriptionRequest, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        url = await _validate_subscription_url(request.url)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    try:
        subscription_id = await asyncio.to_thread(subscriptions.create, user, request.name, url, request.interval, request.enabled, request.urlRepeatable)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    try:
        item = await subscriptions.refresh(subscription_id, user)
    except Exception:
        item = await asyncio.to_thread(subscriptions.get, subscription_id, user)
    return {"subscription": item}


@app.post("/api/subscriptions/gateway-pool/rotate-token")
async def rotate_gateway_pool_token(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    pool = await asyncio.to_thread(subscriptions.rotate_gateway_pool_token)
    await asyncio.to_thread(_record_audit, admin["id"], "rotate_token", "gateway_pool", "1")
    return {"gatewayPool": pool}


@app.post("/api/subscriptions/gateway-pool/health-check")
async def check_gateway_pool_health(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    await health_monitor.probe_active_subscriptions()
    pool = await asyncio.to_thread(subscriptions.gateway_pool_summary)
    return {"gatewayPool": pool, "probes": health_monitor.all_subscription_probes()}


@app.get("/sub/gateway/{token}/clash.yaml", response_class=PlainTextResponse)
@app.get("/sub/gateway/{token}/mihomo.yaml", response_class=PlainTextResponse, include_in_schema=False)
async def clash_gateway_pool_delivery(token: str) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(subscriptions.gateway_pool_delivery, token, "clash")
        return PlainTextResponse(
            payload,
            media_type="application/yaml",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-gateway-clash.yaml"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="网关节点池链接不存在或已失效") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/sub/gateway/{token}/surge.conf", response_class=PlainTextResponse)
async def surge_gateway_pool_delivery(token: str, request: Request) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(subscriptions.gateway_pool_delivery, token, "surge", str(request.url))
        return PlainTextResponse(
            payload,
            media_type="text/plain; charset=utf-8",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-gateway-surge.conf"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="网关节点池链接不存在或已失效") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.patch("/api/subscriptions/{subscription_id}")
async def update_subscription(subscription_id: str, request: SubscriptionUpdateRequest, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    updates = request.model_dump(exclude_none=True)
    if "url" in updates:
        try:
            updates["url"] = await _validate_subscription_url(str(updates["url"]))
        except ValueError as exc:
            raise HTTPException(status_code=422, detail=str(exc)) from exc
    try:
        await asyncio.to_thread(subscriptions.update, subscription_id, user, updates)
        return {"subscription": await asyncio.to_thread(subscriptions.get, subscription_id, user)}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc


@app.delete("/api/subscriptions/{subscription_id}")
async def delete_subscription(subscription_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, bool]:
    try:
        was_gateway = await asyncio.to_thread(subscriptions.delete, subscription_id, user)
        affected_combo = await asyncio.to_thread(combos.prune_subscription, subscription_id)
        if was_gateway or affected_combo:
            await rule_workspace.apply()
            asyncio.create_task(health_monitor.probe_after_source_change())
        return {"ok": True}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="订阅已删除，但网关恢复基础节点配置失败") from exc


@app.post("/api/subscriptions/{subscription_id}/refresh")
async def refresh_subscription(subscription_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await subscriptions.refresh(subscription_id, user)
        if item["gatewayEnabled"] or await asyncio.to_thread(combos.contains_in_gateway, subscription_id):
            await rule_workspace.apply()
            asyncio.create_task(health_monitor.probe_after_source_change())
        return {"subscription": item}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="订阅源暂时无法访问") from exc


@app.post("/api/subscriptions/{subscription_id}/health-check")
async def check_subscription_health(subscription_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await asyncio.to_thread(subscriptions.get, subscription_id, user)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    active_ids = await asyncio.to_thread(_active_subscription_ids)
    is_active = str(subscription_id) in active_ids
    if is_active:
        await health_monitor.probe_active_subscriptions(target_sub_id=str(subscription_id))
    sub_health = evaluate_subscription_health(
        item,
        health_monitor.subscription_probe(str(subscription_id)),
        active_in_gateway=is_active,
    )
    return {"subscription": {**item, "health": sub_health}, "health": sub_health}


@app.get("/api/subscriptions/{subscription_id}/filter")
async def get_subscription_filter(
    subscription_id: str,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    try:
        return await asyncio.to_thread(subscriptions.filter_workspace, subscription_id, user)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/subscriptions/{subscription_id}/filter/preview")
async def preview_subscription_filter(
    subscription_id: str,
    request: SubscriptionFilterRequest,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    try:
        return await asyncio.to_thread(
            subscriptions.preview_filter,
            subscription_id,
            user,
            request.model_dump(exclude={"source"}),
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.put("/api/subscriptions/{subscription_id}/filter")
async def update_subscription_filter(
    subscription_id: str,
    request: SubscriptionFilterRequest,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    try:
        previous = await asyncio.to_thread(subscriptions.filter_workspace, subscription_id, user)
        filter_config = request.model_dump(exclude={"source"})
        item = await asyncio.to_thread(
            subscriptions.update_filter,
            subscription_id,
            user,
            filter_config,
            request.source,
        )
        in_gateway = item["gatewayEnabled"] or await asyncio.to_thread(combos.contains_in_gateway, subscription_id)
        if in_gateway:
            try:
                await rule_workspace.apply()
            except Exception:
                await asyncio.to_thread(
                    subscriptions.update_filter,
                    subscription_id,
                    user,
                    previous["filter"],
                    previous["subscription"]["filterSource"],
                )
                raise
        await asyncio.to_thread(
            _record_audit,
            user["id"],
            "update",
            "subscription_filter",
            subscription_id,
            "ok",
            {"source": request.source, "kept": item["filterPreview"]["kept"], "excluded": item["filterPreview"]["excluded"]},
        )
        return {"subscription": item}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="过滤规则已回滚，因为 mihomo 拒绝了新节点配置") from exc


@app.post("/api/subscriptions/{subscription_id}/analyze-filter")
async def analyze_subscription_filter(
    subscription_id: str,
    request: SubscriptionAIAnalyzeRequest,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    try:
        await asyncio.to_thread(_claim_ai_analysis, int(user["id"]))
        _, nodes, current_filter = await asyncio.to_thread(subscriptions.ai_inventory, subscription_id, user)
        async with AI_ANALYSIS_SEMAPHORE:
            analysis = await subscription_ai.analyze(nodes, current_filter, request.instruction)
        await asyncio.to_thread(subscriptions.save_ai_analysis, subscription_id, analysis)
        await asyncio.to_thread(
            _record_audit,
            user["id"],
            "analyze",
            "subscription_filter",
            subscription_id,
            "ok",
            {"provider": analysis["provider"], "model": analysis["model"], "nodeCount": len(nodes)},
        )
        return {"analysis": analysis}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="AI 提供商暂时无法访问") from exc


@app.post("/api/subscriptions/{subscription_id}/rotate-token")
async def rotate_subscription_token(subscription_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await asyncio.to_thread(subscriptions.rotate_token, subscription_id, user)
        return {"subscription": item}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在或无权访问") from exc


@app.post("/api/subscriptions/{subscription_id}/activate")
async def activate_subscription(subscription_id: str, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    previous_subs = await asyncio.to_thread(subscriptions.gateway_ids)
    previous_combo = await asyncio.to_thread(combos.gateway_id)
    try:
        await asyncio.to_thread(subscriptions.activate, subscription_id)
        result = await rule_workspace.apply()
        current_subs = await asyncio.to_thread(subscriptions.gateway_ids)
        try:
            await g94_supervisor.sync()
        except Exception:
            logger.warning("g94 supervisor sync after subscription activate failed", exc_info=True)
        asyncio.create_task(health_monitor.probe_after_source_change())
        await asyncio.to_thread(_record_audit, admin["id"], "activate", "subscription", subscription_id)
        return {
            "ok": True,
            "gatewaySubscription": subscription_id,
            "gatewaySubscriptions": current_subs,
            "revision": result["revision"],
        }
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在") from exc
    except (ValueError, httpx.HTTPError) as exc:
        try:
            if previous_subs:
                await asyncio.to_thread(subscriptions.set_gateway_ids, previous_subs)
            elif previous_combo:
                await asyncio.to_thread(combos.activate, previous_combo)
            else:
                await asyncio.to_thread(subscriptions.set_gateway_ids, [])
            await rule_workspace.apply(restoring=True)
        except Exception:
            logger.exception("failed to restore gateway subscription after activation error")
        status = 422 if isinstance(exc, ValueError) else 502
        detail = str(exc) if isinstance(exc, ValueError) else "mihomo 拒绝了订阅节点配置，原网关配置保持不变"
        raise HTTPException(status_code=status, detail=detail) from exc


@app.post("/api/subscriptions/{subscription_id}/deactivate")
async def deactivate_subscription(subscription_id: str, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    previous_subs = await asyncio.to_thread(subscriptions.gateway_ids)
    try:
        await asyncio.to_thread(subscriptions.deactivate, subscription_id)
        result = await rule_workspace.apply()
        current_subs = await asyncio.to_thread(subscriptions.gateway_ids)
        try:
            await g94_supervisor.sync()
        except Exception:
            logger.warning("g94 supervisor sync after subscription deactivate failed", exc_info=True)
        asyncio.create_task(health_monitor.probe_after_source_change())
        await asyncio.to_thread(_record_audit, admin["id"], "deactivate", "subscription", subscription_id)
        return {
            "ok": True,
            "gatewaySubscriptions": current_subs,
            "revision": result["revision"],
        }
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在") from exc
    except (ValueError, httpx.HTTPError) as exc:
        try:
            await asyncio.to_thread(subscriptions.set_gateway_ids, previous_subs)
            await rule_workspace.apply(restoring=True)
        except Exception:
            logger.exception("failed to restore gateway subscription after deactivation error")
        status = 422 if isinstance(exc, ValueError) else 502
        detail = str(exc) if isinstance(exc, ValueError) else "网关恢复基础节点配置失败"
        raise HTTPException(status_code=status, detail=detail) from exc


@app.get("/sub/{token}/clash.yaml", response_class=PlainTextResponse)
@app.get("/sub/{token}/mihomo.yaml", response_class=PlainTextResponse, include_in_schema=False)
async def clash_subscription_delivery(token: str) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(subscriptions.delivery, token, "clash")
        return PlainTextResponse(
            payload,
            media_type="application/yaml",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-clash.yaml"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在、尚未刷新或已停用") from exc


@app.get("/sub/{token}/surge.conf", response_class=PlainTextResponse)
async def surge_subscription_delivery(token: str, request: Request) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(subscriptions.delivery, token, "surge", str(request.url))
        return PlainTextResponse(
            payload,
            media_type="text/plain; charset=utf-8",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-surge.conf"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="订阅不存在、尚未刷新或已停用") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/api/combos")
async def combo_list(user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    items = await asyncio.to_thread(combos.list, user)
    probes = health_monitor.all_subscription_probes()
    for item in items:
        item["health"] = evaluate_combo_health(
            item,
            probes,
            active_in_gateway=bool(item.get("gatewayEnabled")),
        )
    return {"combos": items}


@app.post("/api/combos", status_code=201)
async def create_combo(request: ComboRequest, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await asyncio.to_thread(combos.create, user, request.name, request.subscriptionIds, request.prefixMode)
        probes = health_monitor.all_subscription_probes()
        item["health"] = evaluate_combo_health(item, probes, active_in_gateway=bool(item.get("gatewayEnabled")))
        await asyncio.to_thread(_record_audit, user["id"], "create", "combo", item["id"])
        return {"combo": item}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.patch("/api/combos/{combo_id}")
async def update_combo(combo_id: str, request: ComboUpdateRequest, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        previous = await asyncio.to_thread(combos.get, combo_id, user)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或无权访问") from exc
    updates = request.model_dump(exclude_none=True)
    try:
        item = await asyncio.to_thread(combos.update, combo_id, user, updates)
        if item["gatewayEnabled"]:
            try:
                await rule_workspace.apply()
                asyncio.create_task(health_monitor.probe_after_source_change())
            except Exception:
                await asyncio.to_thread(
                    combos.update,
                    combo_id,
                    user,
                    {
                        "name": previous["name"],
                        "subscriptionIds": previous["subscriptionIds"],
                        "prefixMode": previous["prefixMode"],
                    },
                )
                raise
        probes = health_monitor.all_subscription_probes()
        item["health"] = evaluate_combo_health(item, probes, active_in_gateway=bool(item.get("gatewayEnabled")))
        await asyncio.to_thread(_record_audit, user["id"], "update", "combo", combo_id)
        return {"combo": item}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="组合修改已回滚，因为 mihomo 拒绝了新节点配置") from exc


@app.delete("/api/combos/{combo_id}")
async def delete_combo(combo_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, bool]:
    try:
        was_gateway = await asyncio.to_thread(combos.delete, combo_id, user)
        if was_gateway:
            await rule_workspace.apply()
            asyncio.create_task(health_monitor.probe_after_source_change())
        await asyncio.to_thread(_record_audit, user["id"], "delete", "combo", combo_id)
        return {"ok": True}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或无权访问") from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="组合已删除，但网关恢复基础节点配置失败") from exc


@app.post("/api/combos/{combo_id}/rotate-token")
async def rotate_combo_token(combo_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await asyncio.to_thread(combos.rotate_token, combo_id, user)
        probes = health_monitor.all_subscription_probes()
        item["health"] = evaluate_combo_health(item, probes, active_in_gateway=bool(item.get("gatewayEnabled")))
        return {"combo": item}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或无权访问") from exc


@app.post("/api/combos/{combo_id}/activate")
async def activate_combo(combo_id: str, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    previous_subs = await asyncio.to_thread(subscriptions.gateway_ids)
    previous_combo = await asyncio.to_thread(combos.gateway_id)
    try:
        synced_ids = await asyncio.to_thread(combos.activate, combo_id)
        result = await rule_workspace.apply()
        try:
            await g94_supervisor.sync()
        except Exception:
            logger.warning("g94 supervisor sync after combo activate failed", exc_info=True)
        asyncio.create_task(health_monitor.probe_after_source_change())
        await asyncio.to_thread(_record_audit, admin["id"], "activate", "combo", combo_id)
        return {
            "ok": True,
            "gatewayCombo": combo_id,
            "gatewaySubscriptions": synced_ids,
            "revision": result["revision"],
        }
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在") from exc
    except (ValueError, httpx.HTTPError) as exc:
        try:
            if previous_subs:
                await asyncio.to_thread(subscriptions.set_gateway_ids, previous_subs)
            elif previous_combo and previous_combo != combo_id:
                await asyncio.to_thread(combos.activate, previous_combo)
            else:
                await asyncio.to_thread(subscriptions.set_gateway_ids, [])
            await rule_workspace.apply(restoring=True)
        except Exception:
            logger.exception("failed to restore gateway source after combo activation error")
        status = 422 if isinstance(exc, ValueError) else 502
        detail = str(exc) if isinstance(exc, ValueError) else "mihomo 拒绝了组合节点配置，原网关配置保持不变"
        raise HTTPException(status_code=status, detail=detail) from exc


@app.post("/api/combos/{combo_id}/deactivate")
async def deactivate_combo(combo_id: str, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    previous_subs = await asyncio.to_thread(subscriptions.gateway_ids)
    previous_combo = await asyncio.to_thread(combos.gateway_id)
    try:
        combo_item = await asyncio.to_thread(combos.get, combo_id, admin)
        if previous_combo == combo_id:
            await asyncio.to_thread(combos.deactivate, combo_id)
        else:
            remaining = [sid for sid in previous_subs if sid not in set(combo_item.get("subscriptionIds") or [])]
            await asyncio.to_thread(subscriptions.set_gateway_ids, remaining)
        result = await rule_workspace.apply()
        try:
            await g94_supervisor.sync()
        except Exception:
            logger.warning("g94 supervisor sync after combo deactivate failed", exc_info=True)
        asyncio.create_task(health_monitor.probe_after_source_change())
        await asyncio.to_thread(_record_audit, admin["id"], "deactivate", "combo", combo_id)
        return {"ok": True, "revision": result["revision"]}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在") from exc
    except (ValueError, httpx.HTTPError) as exc:
        try:
            if previous_subs:
                await asyncio.to_thread(subscriptions.set_gateway_ids, previous_subs)
                await rule_workspace.apply(restoring=True)
        except Exception:
            logger.exception("failed to restore gateway combo after deactivation error")
        status = 422 if isinstance(exc, ValueError) else 502
        detail = str(exc) if isinstance(exc, ValueError) else "网关恢复基础节点配置失败"
        raise HTTPException(status_code=status, detail=detail) from exc


@app.post("/api/combos/{combo_id}/refresh")
async def refresh_combo(combo_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        combo_item = await asyncio.to_thread(combos.get, combo_id, user)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或无权访问") from exc
    refreshed = 0
    skipped = 0
    errors: list[str] = []
    for sub_id in combo_item["subscriptionIds"]:
        try:
            sub = await asyncio.to_thread(subscriptions.get, sub_id, user)
        except KeyError:
            skipped += 1
            continue
        if not sub["enabled"] or not sub["urlRepeatable"]:
            skipped += 1
            continue
        try:
            await subscriptions.refresh(sub_id, user)
            refreshed += 1
        except Exception as exc:
            errors.append(f"{sub['name']}: {exc}")
    updated = await asyncio.to_thread(combos.get, combo_id, user)
    if refreshed > 0 and updated["gatewayEnabled"]:
        await rule_workspace.apply()
        asyncio.create_task(health_monitor.probe_after_source_change())
    probes = health_monitor.all_subscription_probes()
    updated["health"] = evaluate_combo_health(updated, probes, active_in_gateway=bool(updated.get("gatewayEnabled")))
    return {"combo": updated, "refreshed": refreshed, "skipped": skipped, "errors": errors}


@app.post("/api/combos/{combo_id}/health-check")
async def check_combo_health(combo_id: str, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    try:
        item = await asyncio.to_thread(combos.get, combo_id, user)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或无权访问") from exc
    is_active = bool(item.get("gatewayEnabled"))
    if is_active:
        await health_monitor.probe_active_subscriptions()
    probes = health_monitor.all_subscription_probes()
    combo_health = evaluate_combo_health(item, probes, active_in_gateway=is_active)
    return {"combo": {**item, "health": combo_health}, "health": combo_health}


@app.get("/sub/combo/{token}/clash.yaml", response_class=PlainTextResponse)
@app.get("/sub/combo/{token}/mihomo.yaml", response_class=PlainTextResponse, include_in_schema=False)
async def clash_combo_delivery(token: str) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(combos.delivery, token, "clash")
        return PlainTextResponse(
            payload,
            media_type="application/yaml",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-combo-clash.yaml"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或链接已失效") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/sub/combo/{token}/surge.conf", response_class=PlainTextResponse)
async def surge_combo_delivery(token: str, request: Request) -> PlainTextResponse:
    try:
        payload = await asyncio.to_thread(combos.delivery, token, "surge", str(request.url))
        return PlainTextResponse(
            payload,
            media_type="text/plain; charset=utf-8",
            headers={"Cache-Control": "no-store", "Content-Disposition": 'inline; filename="egresscope-combo-surge.conf"'},
        )
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="组合订阅不存在或链接已失效") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.get("/api/dashboard")
async def dashboard(
    range: str = Query(default="live", pattern="^(live|1h|6h|24h|7d|14d|month)$"),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    # Dashboard history aggregation is SQLite-heavy.  Keep it off the asyncio
    # event loop so a slow range query cannot stall login, strategy switches,
    # connection termination, or the one-second live refresh itself.
    return await asyncio.to_thread(collector.dashboard, user, range)


@app.get("/api/connections")
async def connections(user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    return {"connections": collector.visible_connections(user)}


def _connection_statistics(
    user: dict[str, Any],
    range_key: str,
    status: str,
    limit: int,
    offset: int,
) -> dict[str, Any]:
    now = int(time.time())
    start = now - CONNECTION_HISTORY_RANGES[range_key]
    allowed = _readable_device_scope(user)
    scope_conditions = ["last_seen_at >= ?"]
    scope_parameters: list[Any] = [start]
    if INFRASTRUCTURE_SOURCE_IPS:
        placeholders = ",".join("?" for _ in INFRASTRUCTURE_SOURCE_IPS)
        scope_conditions.append(f"device NOT IN ({placeholders})")
        scope_parameters.extend(sorted(INFRASTRUCTURE_SOURCE_IPS))
    if allowed is not None:
        if not allowed:
            scope_conditions.append("1 = 0")
        else:
            placeholders = ",".join("?" for _ in allowed)
            scope_conditions.append(f"device IN ({placeholders})")
            scope_parameters.extend(sorted(allowed))
    scope_where = " AND ".join(scope_conditions)
    status_condition = "ended_at IS NULL" if status == "active" else "ended_at IS NOT NULL" if status == "history" else "1 = 1"
    aliases = _aliases()
    with _db() as connection:
        summary = connection.execute(
            f"""
            SELECT COUNT(*) total,
                   SUM(CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END) active,
                   SUM(CASE WHEN ended_at IS NOT NULL THEN 1 ELSE 0 END) history,
                   COUNT(DISTINCT device) devices,
                   COALESCE(SUM(upload_bytes + download_bytes), 0) traffic
            FROM connection_sessions WHERE {scope_where}
            """,
            scope_parameters,
        ).fetchone()
        matched = connection.execute(
            f"SELECT COUNT(*) count FROM connection_sessions WHERE {scope_where} AND {status_condition}",
            scope_parameters,
        ).fetchone()
        rows = connection.execute(
            f"""
            SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
                   started_at,last_seen_at,ended_at,upload_bytes,download_bytes,termination_reason,
                   rule_type,rule_payload,rule_source,rule_source_id,rule_label
            FROM connection_sessions
            WHERE {scope_where} AND {status_condition}
            ORDER BY CASE WHEN ended_at IS NULL THEN 0 ELSE 1 END, last_seen_at DESC
            LIMIT ? OFFSET ?
            """,
            [*scope_parameters, limit, offset],
        ).fetchall()
    live = {row["id"]: row for row in collector.visible_connections(user)}
    sessions = []
    rule_catalog = {"providers": {}, "custom": {}, "fallback": {}}
    if any(row["rule_type"] or row["rule_payload"] for row in rows):
        try:
            rule_catalog = rule_workspace.match_catalog()
        except Exception:
            logger.exception("rule match catalog unavailable while reading connection history")
    for row in rows:
        source_ip = str(row["device"])
        active_row = live.get(str(row["id"]))
        chain_value = row["chain"] or "[]"
        try:
            chain = [str(item) for item in json.loads(chain_value)]
        except (json.JSONDecodeError, TypeError):
            chain = [str(chain_value)] if chain_value else ["DIRECT"]
        started_at = int(row["started_at"] or row["last_seen_at"] or now)
        ended_at = int(row["ended_at"]) if row["ended_at"] is not None else None
        duration_seconds = max(0, (ended_at or now) - started_at)
        rule_match = rule_workspace.resolve_match(
            str(row["rule_type"] or ""),
            str(row["rule_payload"] or ""),
            rule_catalog,
            str(row["rule_label"] or row["rule"] or ""),
        )
        sessions.append(
            {
                "id": str(row["id"]),
                "device": aliases.get(source_ip, source_ip),
                "sourceIP": source_ip,
                "host": str(row["host"] or ""),
                "destinationIP": str(row["destination_ip"] or ""),
                "destinationPort": str(row["destination_port"] or ""),
                "network": str(row["network"] or "tcp"),
                "rule": rule_match["label"],
                "ruleType": rule_match["type"],
                "rulePayload": rule_match["payload"],
                "ruleSource": rule_match["source"],
                "ruleSourceId": rule_match["sourceId"],
                "ruleSourceLabel": rule_match["sourceLabel"],
                "ruleDetail": rule_match["detail"],
                "chain": chain or ["DIRECT"],
                "node": str(active_row.get("node")) if active_row and active_row.get("node") else _runtime_exit_name(chain),
                "startedAt": started_at,
                "lastSeenAt": int(row["last_seen_at"] or started_at),
                "endedAt": ended_at,
                "status": "active" if ended_at is None else "ended",
                "upload": int(row["upload_bytes"] or 0),
                "download": int(row["download_bytes"] or 0),
                "upRate": int(active_row.get("upRate", 0)) if active_row else 0,
                "downRate": int(active_row.get("downRate", 0)) if active_row else 0,
                "durationSeconds": duration_seconds,
                "terminationReason": row["termination_reason"],
            }
        )
    return {
        "range": range_key,
        "status": status,
        "retentionDays": max(settings.retention_days, CONNECTION_SESSION_RETENTION_DAYS),
        "summary": {
            "active": int(summary["active"] or 0),
            "history": int(summary["history"] or 0),
            "total": int(summary["total"] or 0),
            "devices": int(summary["devices"] or 0),
            "traffic": int(summary["traffic"] or 0),
            "matched": int(matched["count"] or 0),
        },
        "sessions": sessions,
    }


def _traffic_ledger(
    user: dict[str, Any],
    range_key: str,
    route: str,
    order: str,
    device: str,
    query: str,
    limit: int,
    offset: int,
    group_mode: str = "device-target",
    visibility: str = "significant",
    target: str = "",
) -> dict[str, Any]:
    """Return target-level spend evidence, with connection detail available on demand."""
    now = int(time.time())
    start = _calendar_start("month", now) if range_key == "month" else now - TRAFFIC_LEDGER_RANGES[range_key]
    allowed = _readable_device_scope(user)
    minimum_group_traffic = (
        TRAFFIC_LEDGER_SIGNIFICANT_BYTES
        if group_mode != "connection" and visibility == "significant"
        else 0
    )
    target_expression = "CASE WHEN trim(host) <> '' THEN lower(rtrim(trim(host), '.')) ELSE trim(destination_ip) END"
    route_expression = "CASE WHEN instr(chain, 'DIRECT') > 0 THEN 'direct' ELSE 'proxy' END"
    conditions = ["last_seen_at >= ?"]
    parameters: list[Any] = [start]
    if route == "proxy":
        conditions.append("instr(chain, 'DIRECT') = 0")
    elif route == "direct":
        conditions.append("instr(chain, 'DIRECT') > 0")
    if INFRASTRUCTURE_SOURCE_IPS:
        placeholders = ",".join("?" for _ in INFRASTRUCTURE_SOURCE_IPS)
        conditions.append(f"device NOT IN ({placeholders})")
        parameters.extend(sorted(INFRASTRUCTURE_SOURCE_IPS))
    if device:
        if allowed is not None and device not in allowed:
            return {
                "range": range_key,
                "route": route,
                "visibility": visibility,
                "summary": {"events": 0, "groups": 0, "allGroups": 0, "hiddenGroups": 0, "traffic": 0, "devices": 0},
                "events": [],
            }
        conditions.append("device = ?")
        parameters.append(device)
    elif allowed is not None:
        if not allowed:
            conditions.append("1 = 0")
        else:
            placeholders = ",".join("?" for _ in allowed)
            conditions.append(f"device IN ({placeholders})")
            parameters.extend(sorted(allowed))
    if query:
        pattern = f"%{query.casefold()}%"
        conditions.append(
            "(lower(host) LIKE ? OR lower(destination_ip) LIKE ? OR lower(device) LIKE ? "
            "OR lower(rule) LIKE ? OR lower(chain) LIKE ?)"
        )
        parameters.extend([pattern] * 5)
    if target:
        normalized_target = target.strip().rstrip(".").casefold()
        conditions.append(f"{target_expression} = ?")
        parameters.append(normalized_target)
    where = " AND ".join(conditions)
    connection_ordering = "upload_bytes + download_bytes DESC, last_seen_at DESC" if order == "traffic" else "last_seen_at DESC, upload_bytes + download_bytes DESC"
    with _db() as connection:
        summary = connection.execute(
            f"""
            SELECT COUNT(*) events, COUNT(DISTINCT device) devices,
                   COALESCE(SUM(upload_bytes), 0) upload,
                   COALESCE(SUM(download_bytes), 0) download
            FROM connection_sessions WHERE {where}
            """,
            parameters,
        ).fetchone()
        if group_mode == "connection":
            rows = connection.execute(
                f"""
                SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
                       started_at,last_seen_at,ended_at,upload_bytes,download_bytes,
                       rule_type,rule_payload,rule_source,rule_source_id,rule_label,
                       1 connection_count, CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END active_connections,
                       1 rule_variants, 1 path_variants, started_at first_started_at,
                       last_seen_at group_last_seen_at, {route_expression} route_key,
                       {target_expression} target_key
                FROM connection_sessions WHERE {where}
                ORDER BY {connection_ordering} LIMIT ? OFFSET ?
                """,
                [*parameters, limit, offset],
            ).fetchall()
            group_count = int(summary["events"] or 0)
        else:
            grouped_summary = connection.execute(
                f"""
                SELECT COUNT(*) all_groups,
                       COALESCE(SUM(CASE WHEN traffic >= ? THEN 1 ELSE 0 END), 0) visible_groups
                FROM (
                    SELECT SUM(upload_bytes + download_bytes) traffic
                    FROM connection_sessions WHERE {where}
                    GROUP BY device, {target_expression}, {route_expression}
                )
                """,
                [minimum_group_traffic, *parameters],
            ).fetchone()
            all_group_count = int(grouped_summary["all_groups"] or 0)
            group_count = int(grouped_summary["visible_groups"] or 0)
            group_ordering = "grouped.upload_bytes + grouped.download_bytes DESC, grouped.group_last_seen_at DESC" if order == "traffic" else "grouped.group_last_seen_at DESC, grouped.upload_bytes + grouped.download_bytes DESC"
            # Keep the two expensive passes narrow.  The previous query materialized
            # ``SELECT *`` as ``filtered`` and then fed that wide CTE into a window
            # function.  A month of connection history can contain large rule/chain
            # strings, so SQLite copied hundreds of megabytes into its temporary
            # store merely to rank representative rows.  On the hardened container
            # (where /tmp is deliberately bounded) that surfaced as the misleading
            # ``database or disk is full`` error even though the persistent volume
            # had plenty of space.
            #
            # Aggregate directly from the source table, rank only IDs and grouping
            # keys, then fetch the wide representative row by primary key after the
            # ranking is complete.  This trades a second indexed scan for a much
            # smaller and bounded temporary working set.
            rows = connection.execute(
                f"""
                WITH grouped AS (
                    SELECT device,
                           {target_expression} target_key,
                           {route_expression} route_key,
                           COUNT(*) connection_count,
                           SUM(CASE WHEN ended_at IS NULL THEN 1 ELSE 0 END) active_connections,
                           SUM(upload_bytes) upload_bytes,
                           SUM(download_bytes) download_bytes,
                           MIN(started_at) first_started_at,
                           MAX(last_seen_at) group_last_seen_at,
                           SUM(MAX(0, COALESCE(ended_at, ?) - started_at)) duration_seconds,
                           COUNT(DISTINCT COALESCE(NULLIF(rule_label, ''), NULLIF(rule, ''), 'unknown')) rule_variants,
                           COUNT(DISTINCT chain) path_variants
                    FROM connection_sessions WHERE {where}
                    GROUP BY device,target_key,route_key
                ), ranked AS (
                    SELECT id,device,
                           {target_expression} target_key,
                           {route_expression} route_key,
                           ROW_NUMBER() OVER (
                               PARTITION BY device,{target_expression},{route_expression}
                               ORDER BY last_seen_at DESC, upload_bytes + download_bytes DESC, id
                           ) row_rank
                    FROM connection_sessions WHERE {where}
                )
                SELECT representative.id,representative.device,representative.host,
                       representative.destination_ip,representative.destination_port,
                       representative.network,representative.rule,representative.chain,
                       representative.started_at,representative.last_seen_at,
                       representative.ended_at,
                       grouped.upload_bytes,grouped.download_bytes,
                       representative.rule_type,representative.rule_payload,
                       representative.rule_source,representative.rule_source_id,
                       representative.rule_label,
                       grouped.connection_count,grouped.active_connections,
                       grouped.rule_variants,grouped.path_variants,
                       grouped.first_started_at,grouped.group_last_seen_at,
                       grouped.duration_seconds,grouped.route_key,grouped.target_key
                FROM grouped JOIN ranked
                  ON ranked.device = grouped.device
                 AND ranked.target_key = grouped.target_key
                 AND ranked.route_key = grouped.route_key
                 AND ranked.row_rank = 1
                JOIN connection_sessions representative ON representative.id = ranked.id
                WHERE grouped.upload_bytes + grouped.download_bytes >= ?
                ORDER BY {group_ordering} LIMIT ? OFFSET ?
                """,
                [now, *parameters, *parameters, minimum_group_traffic, limit, offset],
            ).fetchall()
        if group_mode == "connection":
            all_group_count = group_count
    aliases = _aliases()
    try:
        group_names = set(rule_workspace.summary().get("availablePolicies") or [])
    except Exception:
        logger.exception("strategy catalog unavailable while reading traffic ledger")
        group_names = set()
    try:
        rule_catalog = rule_workspace.match_catalog()
    except Exception:
        logger.exception("rule match catalog unavailable while reading traffic ledger")
        rule_catalog = {"providers": {}, "custom": {}, "fallback": {}}
    events = []
    for row in rows:
        try:
            chain = [str(item) for item in json.loads(str(row["chain"] or "[]"))]
        except (json.JSONDecodeError, TypeError):
            chain = [str(row["chain"] or "")]
        chain = [item for item in chain if item] or ["DIRECT"]
        direct = str(row["route_key"]) == "direct"
        policies = [item for item in chain if item in group_names]
        policy = policies[-1] if policies else ("DIRECT" if direct else (chain[-2] if len(chain) > 1 else chain[-1]))
        node = "DIRECT" if direct else (chain[-1] if chain[-1] != policy else "")
        grouped = group_mode != "connection"
        started_at = int(row["first_started_at"] or row["started_at"] or row["last_seen_at"] or now)
        last_seen_at = int(row["group_last_seen_at"] or row["last_seen_at"] or started_at)
        active_connections = int(row["active_connections"] or 0)
        ended_at = None if active_connections else last_seen_at
        target_host = str(row["host"] or "")
        destination_ip = str(row["destination_ip"] or "")
        service, _ = _service_for(target_host, destination_ip)
        rule_match = rule_workspace.resolve_match(
            str(row["rule_type"] or ""),
            str(row["rule_payload"] or ""),
            rule_catalog,
            str(row["rule_label"] or row["rule"] or ""),
        )
        events.append(
            {
                "id": f"{row['device']}|{row['route_key']}|{row['target_key']}" if grouped else str(row["id"]),
                "latestConnectionId": str(row["id"]),
                "grouped": grouped,
                "status": "active" if ended_at is None else "ended",
                "device": aliases.get(str(row["device"]), str(row["device"])),
                "sourceIP": str(row["device"]),
                "service": service,
                "host": target_host,
                "destinationIP": destination_ip,
                "destinationPort": str(row["destination_port"] or ""),
                "network": str(row["network"] or "tcp"),
                "route": "direct" if direct else "proxy",
                "rule": rule_match["label"],
                "ruleType": rule_match["type"],
                "rulePayload": rule_match["payload"],
                "ruleSource": rule_match["source"],
                "ruleSourceId": rule_match["sourceId"],
                "ruleSourceLabel": rule_match["sourceLabel"],
                "ruleDetail": rule_match["detail"],
                "chain": chain,
                "policyId": policy,
                "nodeId": node,
                "policy": _display_name(policy),
                "node": _display_node_name(node),
                "targetKey": str(row["target_key"] or ""),
                "startedAt": started_at,
                "lastSeenAt": last_seen_at,
                "endedAt": ended_at,
                "durationSeconds": int(row["duration_seconds"] or 0) if grouped else max(0, (ended_at or now) - started_at),
                "spanSeconds": max(0, last_seen_at - started_at),
                "connectionCount": int(row["connection_count"] or 1),
                "activeConnections": active_connections,
                "ruleVariants": int(row["rule_variants"] or 1),
                "pathVariants": int(row["path_variants"] or 1),
                "upload": int(row["upload_bytes"] or 0),
                "download": int(row["download_bytes"] or 0),
                "traffic": int(row["upload_bytes"] or 0) + int(row["download_bytes"] or 0),
            }
        )
    upload = int(summary["upload"] or 0)
    download = int(summary["download"] or 0)
    return {
        "range": range_key,
        "route": route,
        "order": order,
        "visibility": visibility,
        "significantThresholdBytes": TRAFFIC_LEDGER_SIGNIFICANT_BYTES,
        "retentionDays": max(settings.retention_days, CONNECTION_SESSION_RETENTION_DAYS),
        "precision": {"unit": "device-target" if group_mode != "connection" else "connection", "target": "host-or-ip", "urlPathAvailable": False},
        "summary": {
            "events": int(summary["events"] or 0),
            "groups": group_count,
            "allGroups": all_group_count,
            "hiddenGroups": max(0, all_group_count - group_count),
            "devices": int(summary["devices"] or 0),
            "upload": upload,
            "download": download,
            "traffic": upload + download,
        },
        "events": events,
    }


@app.get("/api/connection-statistics")
async def connection_statistics(
    range: str = Query(default="24h", pattern="^(1h|6h|24h|7d|30d)$"),
    status: str = Query(default="active", pattern="^(active|history|all)$"),
    limit: int = Query(default=500, ge=1, le=1000),
    offset: int = Query(default=0, ge=0),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    return await asyncio.to_thread(_connection_statistics, user, range, status, limit, offset)


@app.get("/api/traffic-ledger")
async def traffic_ledger(
    range: str = Query(default="24h", pattern="^(live|1h|6h|24h|7d|14d|month)$"),
    route: str = Query(default="proxy", pattern="^(proxy|direct|all)$"),
    order: str = Query(default="traffic", pattern="^(traffic|recent)$"),
    group: str = Query(default="device-target", pattern="^(device-target|connection)$"),
    visibility: str = Query(default="significant", pattern="^(significant|all)$"),
    device: str = Query(default="", max_length=80),
    query: str = Query(default="", max_length=120),
    target: str = Query(default="", max_length=253),
    limit: int = Query(default=100, ge=1, le=500),
    offset: int = Query(default=0, ge=0),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    # SQLite uses a bounded on-tmpfs temporary store in production.  Serialize
    # the relatively rare ledger aggregation so simultaneous browser refreshes
    # cannot exhaust that shared store and turn otherwise valid queries into
    # HTTP 500 responses.
    cache_key = (
        int(user.get("id") or 0),
        str(user.get("role") or ""),
        tuple(sorted(str(item) for item in (user.get("allowedDevices") or []))),
        range, route, order, group, visibility, device.strip(), query.strip(), target.strip(), limit, offset,
    )
    cached = _traffic_ledger_cache.get(cache_key)
    if cached and time.monotonic() - cached[0] <= TRAFFIC_LEDGER_CACHE_TTL_SECONDS:
        return cached[1]
    async with TRAFFIC_LEDGER_QUERY_SEMAPHORE:
        # Recheck after waiting: a concurrent identical request may already have
        # produced the result while this request was queued.
        cached = _traffic_ledger_cache.get(cache_key)
        if cached and time.monotonic() - cached[0] <= TRAFFIC_LEDGER_CACHE_TTL_SECONDS:
            return cached[1]
        result = await asyncio.to_thread(
            _traffic_ledger, user, range, route, order, device.strip(), query.strip(), limit, offset, group, visibility,
            target.strip(),
        )
        if len(_traffic_ledger_cache) >= TRAFFIC_LEDGER_CACHE_MAX_ENTRIES:
            _traffic_ledger_cache.clear()
        _traffic_ledger_cache[cache_key] = (time.monotonic(), result)
        return result


@app.delete("/api/connections")
async def close_all_connections(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, bool]:
    try:
        await mihomo.delete("/connections")
        await asyncio.to_thread(_record_audit, admin["id"], "terminate_all", "connection", None)
        return {"ok": True}
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="无法终止全部连接") from exc


@app.delete("/api/connections/{connection_id}")
async def close_connection(connection_id: str, admin: dict[str, Any] = Depends(admin_user)) -> dict[str, bool]:
    try:
        await mihomo.delete(f"/connections/{quote(connection_id, safe='')}")
        with _db() as connection:
            connection.execute(
                "UPDATE connection_sessions SET ended_at = ?, termination_reason = 'admin', terminated_by = ? WHERE id = ?",
                (int(time.time()), admin["id"], connection_id),
            )
        await asyncio.to_thread(_record_audit, admin["id"], "terminate", "connection", connection_id)
        return {"ok": True}
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="无法终止该连接") from exc


@app.get("/api/device-aliases")
async def device_aliases(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    # The route is admin-only, so a per-viewer subset branch would be dead code.
    aliases = {address: label for address, label in _aliases().items() if not _is_infrastructure_source(address)}
    return {"aliases": aliases, "devices": await asyncio.to_thread(_known_devices, admin)}


async def _live_proxy_config(response: Response) -> dict[str, Any]:
    response.headers["Cache-Control"] = "no-store"
    response.headers["Vary"] = "Cookie"
    try:
        return await mihomo.get("/configs")
    except (httpx.HTTPError, RuntimeError) as exc:
        raise HTTPException(status_code=502, detail="无法读取当前代理配置，请检查 mihomo 状态", headers={"Cache-Control": "no-store"}) from exc


@app.get("/api/gateway/proxy")
async def gateway_proxy(response: Response, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    config = await _live_proxy_config(response)
    return await asyncio.to_thread(proxy_access, config, settings.lan_network)


@app.get("/api/gateway/proxy/credentials")
async def gateway_proxy_credentials(response: Response, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    config = await _live_proxy_config(response)
    paths = [path for path in (getattr(settings, "managed_config_path", None), settings.config_path) if path is not None]
    try:
        accounts = await asyncio.to_thread(proxy_credentials, config, paths)
    except ValueError as exc:
        raise HTTPException(status_code=502, detail="无法读取代理密码，请检查已应用的 mihomo 配置文件", headers={"Cache-Control": "no-store"}) from exc
    return {"accounts": accounts}


@app.get("/api/gateway/health")
async def gateway_health(_: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    return {"health": health_monitor.gateway_snapshot()}


@app.post("/api/gateway/health/check")
async def check_gateway_health(_: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    return {"health": await health_monitor.probe_gateway(force=True)}


@app.get("/api/gateway/runtime")
async def gateway_runtime(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    return await asyncio.to_thread(_gateway_runtime)


@app.get("/api/gateway/events")
async def gateway_events(
    level: str = Query(default="all", pattern="^(all|info|warning|error)$"),
    query: str = Query(default="", max_length=100),
    limit: int = Query(default=200, ge=1, le=500),
    offset: int = Query(default=0, ge=0),
    _: dict[str, Any] = Depends(admin_user),
) -> dict[str, Any]:
    return await asyncio.to_thread(_gateway_events, level, query.strip(), limit, offset)


@app.put("/api/device-aliases")
async def update_device_aliases(request: DeviceAliasesRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    normalized: dict[str, str] = {}
    for address, alias in request.aliases.items():
        try:
            parsed = ipaddress.ip_address(address.strip())
        except ValueError as exc:
            raise HTTPException(status_code=422, detail=f"无效的设备 IP：{address}") from exc
        label = alias.strip()
        if not label or len(label) > 80:
            raise HTTPException(status_code=422, detail=f"设备 {address} 的名称需为 1–80 个字符")
        normalized[str(parsed)] = label
    settings.device_aliases_path.parent.mkdir(parents=True, exist_ok=True)
    temporary = settings.device_aliases_path.with_suffix(".tmp")
    temporary.write_text(json.dumps(normalized, ensure_ascii=False, indent=2) + "\n")
    os.replace(temporary, settings.device_aliases_path)
    return {"aliases": normalized}


@app.get("/api/audit")
async def audit_query(
    from_ts: int = Query(default_factory=lambda: int(time.time()) - 86400),
    to_ts: int = Query(default_factory=lambda: int(time.time())),
    device: str | None = None,
    chain: str | None = None,
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    if to_ts <= from_ts or to_ts - from_ts > settings.retention_days * 86400:
        raise HTTPException(status_code=422, detail=f"查询范围必须在 1 秒到 {settings.retention_days} 天之间")
    conditions = ["ts >= ?", "ts <= ?"]
    values: list[Any] = [from_ts, to_ts]
    if device:
        conditions.append("device = ?")
        values.append(device)
    if chain:
        conditions.append("chain = ?")
        values.append(chain)
    allowed = _readable_device_scope(user)
    if allowed is not None:
        conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
        values.extend(sorted(allowed))
    where = " AND ".join(conditions)
    with _db() as connection:
        timeline_rows = connection.execute(
            f"SELECT (ts / 60) * 60 minute, SUM(up_bytes) up, SUM(down_bytes) down FROM traffic_samples WHERE {where} GROUP BY minute ORDER BY minute",
            values,
        ).fetchall()
        device_rows = connection.execute(
            f"SELECT device, SUM(up_bytes) up, SUM(down_bytes) down, MAX(active) active FROM traffic_samples WHERE {where} GROUP BY device ORDER BY up + down DESC LIMIT 50",
            values,
        ).fetchall()
        chain_rows = connection.execute(
            f"SELECT chain, SUM(up_bytes) up, SUM(down_bytes) down FROM traffic_samples WHERE {where} GROUP BY chain ORDER BY up + down DESC LIMIT 50",
            values,
        ).fetchall()
    return {
        "timeline": [{"time": _display_datetime(row["minute"]).isoformat(), "up": int(row["up"] or 0), "down": int(row["down"] or 0)} for row in timeline_rows],
        "devices": [dict(row) for row in device_rows if not _is_infrastructure_source(str(row["device"]))],
        "chains": [dict(row) for row in chain_rows],
    }


ANALYSIS_RANGES = {key: value[0] for key, value in DASHBOARD_TIMELINE_RANGES.items()}
SERVICE_ICONS = {"OpenAI": "openai", "Telegram": "telegram", "X (Twitter)": "x", "GitHub": "github", "Microsoft": "microsoft", "Apple": "apple", "Google": "google", "Cloudflare": "cloudflare", "Direct IP": "direct"}


@app.get("/api/traffic-analysis")
async def traffic_analysis(
    range: str = Query(default="24h"),
    device: str | None = None,
    groupBy: str = Query(default="service", pattern="^(service|target)$"),
    metric: str = Query(default="traffic", pattern="^(traffic|connections)$"),
    service: str | None = None,
    attributionPeriod: str = Query(default="day", pattern="^(hour|day|month)$"),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    if range not in ANALYSIS_RANGES:
        raise HTTPException(status_code=422, detail="不支持的时间范围")
    started_at, seconds, _, _ = _range_window(range)
    use_daily = range == "month"
    if not use_daily and seconds > settings.retention_days * 86400:
        raise HTTPException(status_code=422, detail=f"当前审计数据仅保留 {settings.retention_days} 天")
    allowed = _readable_device_scope(user)
    if allowed is not None and device and device not in allowed:
        raise HTTPException(status_code=404, detail="设备不存在或无权查看")
    time_column = "day_start" if use_daily else "ts"
    source_table = "traffic_detail_daily_rollups" if use_daily else "traffic_detail_samples"
    conditions = [f"{time_column} >= ?"]
    values: list[Any] = [started_at]
    if device:
        conditions.append("device = ?")
        values.append(device)
    elif allowed is not None:
        conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
        values.extend(sorted(allowed))
    where = " AND ".join(conditions)
    primary = "service" if groupBy == "service" else "host"
    with _db() as connection:
        rows = connection.execute(
            f"SELECT {primary} name, MIN(service) service, SUM(up_bytes) up, SUM(down_bytes) down, SUM(connections) connections FROM {source_table} WHERE {where} AND exit_mode = 'proxy' GROUP BY {primary}",
            values,
        ).fetchall()
        detail_rows = connection.execute(
            f"SELECT service, host, SUM(up_bytes) up, SUM(down_bytes) down, SUM(connections) connections FROM {source_table} WHERE {where} AND exit_mode = 'proxy' GROUP BY service, host ORDER BY up + down DESC",
            values,
        ).fetchall() if groupBy == "service" else []
        proxy_device_rows = connection.execute(
            f"SELECT DISTINCT device FROM {source_table} WHERE {where} AND exit_mode = 'proxy' AND device != 'unknown'",
            values,
        ).fetchall()
        total_table = "traffic_daily_rollups" if use_daily else "traffic_samples"
        total_time = "day_start" if use_daily else "ts"
        total_conditions = [f"{total_time} >= ?"]
        total_values: list[Any] = [started_at]
        if device:
            total_conditions.append("device = ?")
            total_values.append(device)
        elif allowed is not None:
            total_conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
            total_values.extend(sorted(allowed))
        total_where = " AND ".join(total_conditions)
        total_row = connection.execute(
            f"SELECT COALESCE(SUM(up_bytes),0) up,COALESCE(SUM(down_bytes),0) down FROM {total_table} WHERE {total_where}",
            total_values,
        ).fetchone()
        class_table = "traffic_class_daily_rollups" if use_daily else "traffic_samples"
        class_time = "day_start" if use_daily else "ts"
        class_expression = "route_class" if use_daily else "CASE WHEN chain = 'DIRECT' THEN 'direct' WHEN chain = 'UNKNOWN' THEN 'unknown' ELSE 'proxy' END"
        class_conditions = [f"{class_time} >= ?"]
        class_values: list[Any] = [started_at]
        if device:
            class_conditions.append("device = ?")
            class_values.append(device)
        elif allowed is not None:
            class_conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
            class_values.extend(sorted(allowed))
        class_rows = connection.execute(
            f"SELECT {class_expression} route_class,COALESCE(SUM(up_bytes),0) up,COALESCE(SUM(down_bytes),0) down FROM {class_table} WHERE {' AND '.join(class_conditions)} GROUP BY {class_expression}",
            class_values,
        ).fetchall()
    total_up, total_down = int(total_row["up"] or 0), int(total_row["down"] or 0)
    class_totals = {str(row["route_class"]): (int(row["up"] or 0), int(row["down"] or 0)) for row in class_rows}

    def reconcile_classes(total: int, direct: int, proxy: int) -> tuple[int, int, int]:
        classified = direct + proxy
        if classified <= total:
            return direct, proxy, total - classified
        if classified <= 0:
            return 0, 0, total
        direct_scaled = direct * total // classified
        return direct_scaled, total - direct_scaled, 0

    direct_up, proxy_up, unknown_up = reconcile_classes(
        total_up, class_totals.get("direct", (0, 0))[0], class_totals.get("proxy", (0, 0))[0]
    )
    direct_down, proxy_down, unknown_down = reconcile_classes(
        total_down, class_totals.get("direct", (0, 0))[1], class_totals.get("proxy", (0, 0))[1]
    )
    total_connections = sum(int(row["connections"] or 0) for row in rows)
    raw_detail_total = sum(int(row["up"] or 0) + int(row["down"] or 0) for row in rows)
    detail_scale = (proxy_up + proxy_down) / raw_detail_total if raw_detail_total else 0
    denominator = total_connections if metric == "connections" else proxy_up + proxy_down
    details: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for row in detail_rows:
        details[row["service"]].append({"host": row["host"], "up": round(int(row["up"] or 0) * detail_scale), "down": round(int(row["down"] or 0) * detail_scale), "connections": int(row["connections"] or 0)})
    items = []
    for row in rows:
        up, down, connections_count = round(int(row["up"] or 0) * detail_scale), round(int(row["down"] or 0) * detail_scale), int(row["connections"] or 0)
        value = connections_count if metric == "connections" else up + down
        service_name = row["name"] if groupBy == "service" else row["service"]
        items.append({"id": row["name"], "name": row["name"], "service": service_name, "icon": SERVICE_ICONS.get(service_name, "globe"), "up": up, "down": down, "traffic": up + down, "connections": connections_count, "percent": round(value / denominator * 100, 1) if denominator else 0, "details": details.get(row["name"], [])[:12]})
    items.sort(key=lambda item: item["connections"] if metric == "connections" else item["traffic"], reverse=True)
    matching_item = next((item for item in items if service and (item["name"] == service or item["service"] == service)), None)
    selected_service = matching_item["service"] if matching_item else (items[0]["service"] if items else "")
    attribution = {"service": selected_service, "period": attributionPeriod, "buckets": [], "devices": []}
    if selected_service:
        now = int(time.time())
        if attributionPeriod == "hour":
            attr_table, attr_time, attr_start, attr_bucket = "traffic_detail_samples", "ts", now - 24 * 3600, 3600
            bucket_expr = f"({attr_time} / {attr_bucket}) * {attr_bucket}"
        elif attributionPeriod == "day":
            attr_table, attr_time, attr_start = "traffic_detail_daily_rollups", "day_start", _calendar_start("day", now - 6 * 86400)
            bucket_expr = attr_time
        else:
            attr_table, attr_time, attr_start = "traffic_detail_daily_rollups", "day_start", _calendar_start("year", now) - 32 * 86400
            offset_seconds = int(_display_datetime().utcoffset().total_seconds())
            bucket_expr = f"strftime('%Y-%m', {attr_time}, 'unixepoch', '{offset_seconds:+d} seconds')"
        attr_conditions = [f"{attr_time} >= ?", "service = ?", "exit_mode = 'proxy'"]
        attr_values: list[Any] = [attr_start, selected_service]
        if device:
            attr_conditions.append("device = ?")
            attr_values.append(device)
        elif allowed is not None:
            attr_conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
            attr_values.extend(sorted(allowed))
        with _db() as connection:
            attr_rows = connection.execute(
                f"SELECT {bucket_expr} bucket,device,SUM(up_bytes + down_bytes) total FROM {attr_table} WHERE {' AND '.join(attr_conditions)} GROUP BY bucket,device ORDER BY bucket",
                attr_values,
            ).fetchall()
        aliases = _aliases()
        bucket_map: dict[str, dict[str, Any]] = {}
        device_totals: dict[str, int] = defaultdict(int)
        for row in attr_rows:
            raw_bucket = row["bucket"]
            if attributionPeriod == "month":
                label = str(raw_bucket)
            else:
                label = _display_datetime(int(raw_bucket)).strftime("%H:%M" if attributionPeriod == "hour" else "%m-%d")
            bucket = bucket_map.setdefault(str(raw_bucket), {"time": label, "values": {}})
            amount = round(int(row["total"] or 0) * detail_scale)
            bucket["values"][str(row["device"])] = amount
            device_totals[str(row["device"])] += amount
        attributed_total = sum(device_totals.values()) or 1
        attribution = {
            "service": selected_service,
            "period": attributionPeriod,
            "buckets": list(bucket_map.values()),
            "devices": [
                {"ip": ip, "name": aliases.get(ip, ip), "traffic": amount, "percent": round(amount / attributed_total * 100, 1)}
                for ip, amount in sorted(device_totals.items(), key=lambda item: item[1], reverse=True)[:6]
                if not _is_infrastructure_source(ip)
            ],
        }
    return {
        "range": range,
        "groupBy": groupBy,
        "metric": metric,
        "totals": {
            "up": total_up,
            "down": total_down,
            "traffic": total_up + total_down,
            "connections": total_connections,
            "proxyUp": proxy_up,
            "proxyDown": proxy_down,
            "proxy": proxy_up + proxy_down,
            "directUp": direct_up,
            "directDown": direct_down,
            "direct": direct_up + direct_down,
            "unknownUp": unknown_up,
            "unknownDown": unknown_down,
            "unknown": unknown_up + unknown_down,
            "proxyDevices": sum(1 for row in proxy_device_rows if not _is_infrastructure_source(str(row["device"]))),
        },
        "items": items[:50],
        "attribution": attribution,
        "generatedAt": int(time.time()),
    }


@app.get("/api/traffic-history")
async def traffic_history(user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    allowed = _readable_device_scope(user)
    conditions: list[str] = []
    values: list[Any] = []
    if allowed is not None:
        conditions.append(f"device IN ({','.join('?' for _ in allowed)})")
        values.extend(sorted(allowed))
    where = f"WHERE {' AND '.join(conditions)}" if conditions else ""
    with _db() as connection:
        rows = connection.execute(
            f"SELECT day_start,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_daily_rollups {where} GROUP BY day_start ORDER BY day_start",
            values,
        ).fetchall()
        direct_conditions = [*conditions, "route_class = 'direct'"]
        direct_where = f"WHERE {' AND '.join(direct_conditions)}"
        direct_rows = connection.execute(
            f"SELECT day_start,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_class_daily_rollups {direct_where} GROUP BY day_start ORDER BY day_start",
            values,
        ).fetchall()
    direct_by_day = {int(row["day_start"]): (int(row["up"] or 0), int(row["down"] or 0)) for row in direct_rows}
    month_totals: dict[str, dict[str, int]] = defaultdict(lambda: {"up": 0, "down": 0})
    year_totals: dict[str, dict[str, int]] = defaultdict(lambda: {"up": 0, "down": 0})
    for row in rows:
        moment = _display_datetime(int(row["day_start"]))
        month_key, year_key = moment.strftime("%Y-%m"), moment.strftime("%Y")
        direct_up, direct_down = direct_by_day.get(int(row["day_start"]), (0, 0))
        proxy_up = max(0, int(row["up"] or 0) - direct_up)
        proxy_down = max(0, int(row["down"] or 0) - direct_down)
        for totals in (month_totals[month_key], year_totals[year_key]):
            totals["up"] += proxy_up
            totals["down"] += proxy_down

    def period_rows(source: dict[str, dict[str, int]], monthly: bool) -> list[dict[str, Any]]:
        result = []
        for period in sorted(source, reverse=True):
            totals = source[period]
            result.append(
                {
                    "period": period,
                    "label": f"{period[:4]} 年 {int(period[5:])} 月" if monthly else f"{period} 年",
                    "up": totals["up"],
                    "down": totals["down"],
                    "total": totals["up"] + totals["down"],
                }
            )
        return result

    now = _display_datetime()
    current_month = now.strftime("%Y-%m")
    previous_month = _display_datetime(_calendar_start("month") - 1).strftime("%Y-%m")
    current_year = now.strftime("%Y")
    previous_year = str(int(current_year) - 1)
    months, years = period_rows(month_totals, True), period_rows(year_totals, False)
    total_for = lambda source, key: sum(source.get(key, {}).values())
    return {
        "currentMonth": total_for(month_totals, current_month),
        "previousMonth": total_for(month_totals, previous_month),
        "currentYear": total_for(year_totals, current_year),
        "previousYear": total_for(year_totals, previous_year),
        "recordedTotal": sum(item["total"] for item in years),
        "months": months,
        "years": years,
    }


@app.get("/api/devices/{device_ip}")
async def device(
    device_ip: str,
    range: str = Query(default="live", pattern="^(live|1h|6h|24h|7d|14d|month)$"),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    if _is_infrastructure_source(device_ip):
        raise HTTPException(status_code=404, detail="设备不存在或无权查看")
    visible = await asyncio.to_thread(_known_devices, user)
    selected = next((row for row in visible if row["ip"] == device_ip), None)
    if not selected:
        raise HTTPException(status_code=404, detail="设备不存在或无权查看")
    connections = collector.visible_connections(user)
    relevant = [row for row in connections if row["sourceIP"] == device_ip]
    destinations: dict[str, dict[str, Any]] = {}
    for row in relevant:
        key = row["host"] or row["destinationIP"]
        item = destinations.setdefault(key, {"host": key, "rule": row["rule"], "rate": 0, "up": 0, "down": 0, "traffic": 0, "connections": 0})
        item["rate"] += row["upRate"] + row["downRate"]
        item["up"] += int(row.get("upload") or 0)
        item["down"] += int(row.get("download") or 0)
        item["traffic"] = item["up"] + item["down"]
        item["connections"] += 1
    started_at, range_seconds, bucket_seconds, time_format = _range_window(range)
    with _db() as connection:
        if range == "month":
            history = connection.execute(
                "SELECT day_start bucket, SUM(up_bytes) up, SUM(down_bytes) down "
                "FROM traffic_daily_rollups WHERE device = ? AND day_start >= ? GROUP BY day_start ORDER BY day_start",
                (device_ip, started_at),
            ).fetchall()
            historical_destinations = connection.execute(
                "SELECT host, MIN(service) service, SUM(up_bytes) up, SUM(down_bytes) down, SUM(connections) connections "
                "FROM traffic_detail_daily_rollups WHERE device = ? AND day_start >= ? GROUP BY host ORDER BY up + down DESC LIMIT 100",
                (device_ip, started_at),
            ).fetchall()
            flow_rows = connection.execute(
                "SELECT rule,chain,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_flow_daily_rollups "
                "WHERE device = ? AND day_start >= ? GROUP BY rule,chain ORDER BY up + down DESC",
                (device_ip, started_at),
            ).fetchall()
        else:
            history = connection.execute(
                "SELECT (ts / ?) * ? bucket, SUM(up_bytes) up, SUM(down_bytes) down "
                "FROM traffic_samples WHERE device = ? AND ts >= ? GROUP BY bucket ORDER BY bucket",
                (bucket_seconds, bucket_seconds, device_ip, started_at),
            ).fetchall()
            historical_destinations = connection.execute(
                "SELECT host, MIN(service) service, SUM(up_bytes) up, SUM(down_bytes) down, SUM(connections) connections "
                "FROM traffic_detail_samples WHERE device = ? AND ts >= ? GROUP BY host ORDER BY up + down DESC LIMIT 100",
                (device_ip, started_at),
            ).fetchall()
            flow_rows = connection.execute(
                "SELECT rule,chain,SUM(up_bytes) up,SUM(down_bytes) down FROM traffic_flow_samples "
                "WHERE device = ? AND ts >= ? GROUP BY rule,chain ORDER BY up + down DESC",
                (device_ip, started_at),
            ).fetchall()
        if not flow_rows:
            fallback_table = "traffic_daily_rollups" if range == "month" else "traffic_samples"
            fallback_time = "day_start" if range == "month" else "ts"
            flow_rows = connection.execute(
                f"SELECT '历史汇总' rule,json_array(chain) chain,SUM(up_bytes) up,SUM(down_bytes) down FROM {fallback_table} "
                f"WHERE device = ? AND {fallback_time} >= ? GROUP BY chain ORDER BY up + down DESC",
                (device_ip, started_at),
            ).fetchall()
    timeline = _traffic_timeline(history, time_format)
    range_summary = _traffic_summary(history)
    sampled_seconds = max(1, min(range_seconds, (int(history[-1]["bucket"]) - int(history[0]["bucket"]) + bucket_seconds) if history else bucket_seconds))
    range_destinations = [
        {
            "host": row["host"],
            "rule": row["service"],
            "rate": round((int(row["up"] or 0) + int(row["down"] or 0)) / sampled_seconds),
            "up": int(row["up"] or 0),
            "down": int(row["down"] or 0),
            "traffic": int(row["up"] or 0) + int(row["down"] or 0),
            "connections": int(row["connections"] or 0),
        }
        for row in historical_destinations
    ]
    return {
        **selected,
        "vendor": "局域网设备",
        "range": range,
        "flow": _usage_flow(str(selected.get("name") or device_ip), flow_rows),
        "flowRange": range,
        "destinations": (sorted(destinations.values(), key=lambda item: item["rate"], reverse=True)[:8] or range_destinations) if range == "live" else range_destinations,
        "timeline": timeline,
        "timelineBucketSeconds": bucket_seconds,
        "rangeSummary": range_summary,
    }


@app.get("/api/devices/{device_ip}/sessions")
async def device_sessions(
    device_ip: str,
    range: str = Query(default="24h", pattern="^(live|1h|6h|24h|7d|14d|month)$"),
    limit: int = Query(default=200, ge=1, le=1000),
    user: dict[str, Any] = Depends(current_user),
) -> dict[str, Any]:
    allowed = _readable_device_scope(user)
    if _is_infrastructure_source(device_ip) or (allowed is not None and device_ip not in allowed):
        raise HTTPException(status_code=404, detail="设备不存在或无权查看")
    started_at, _, _, _ = _range_window(range)
    with _db() as connection:
        rows = connection.execute(
            """
            SELECT id,device,host,destination_ip,destination_port,network,rule,chain,
                   started_at,last_seen_at,ended_at,upload_bytes,download_bytes,termination_reason
            FROM connection_sessions
            WHERE device = ? AND last_seen_at >= ?
            ORDER BY last_seen_at DESC LIMIT ?
            """,
            (device_ip, started_at, limit),
        ).fetchall()
    sessions = []
    for row in rows:
        try:
            decoded_chain = json.loads(str(row["chain"] or "[]"))
        except (json.JSONDecodeError, TypeError):
            decoded_chain = [str(row["chain"] or "")]
        chain = [str(item) for item in decoded_chain] if isinstance(decoded_chain, list) else [str(decoded_chain)]
        sessions.append(
            {
                **dict(row),
                "chain": chain,
                "traffic": int(row["upload_bytes"] or 0) + int(row["download_bytes"] or 0),
            }
        )
    return {
        "device": device_ip,
        "range": range,
        "sessions": sessions,
    }


@app.get("/api/strategies")
async def strategies(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        return await strategy_payload()
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="mihomo 策略接口当前不可用") from exc


def _affected_connection_ids(payload: dict[str, Any], group_name: str) -> list[str]:
    return [
        str(connection["id"])
        for connection in payload.get("connections", [])
        if connection.get("id") and group_name in [str(item) for item in (connection.get("chains") or [])]
    ]


def _affected_connection_ids_for_groups(payload: dict[str, Any], group_names: set[str]) -> list[str]:
    """Return live connection ids whose recorded chain crosses any group."""
    return [
        str(connection["id"])
        for connection in payload.get("connections", [])
        if connection.get("id")
        and group_names.intersection(str(item) for item in (connection.get("chains") or []))
    ]


@app.put("/api/strategies/{group_name}")
async def select_strategy(group_name: str, request: StrategySelectRequest, user: dict[str, Any] = Depends(current_user)) -> dict[str, Any]:
    if user["role"] != "admin":
        raise HTTPException(status_code=403, detail="只有管理员可以切换策略")
    started = time.monotonic()
    try:
        proxy_payload = await mihomo.get("/proxies")
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="mihomo 策略接口当前不可用") from exc
    group = (proxy_payload.get("proxies") or {}).get(group_name)
    if not isinstance(group, dict):
        raise HTTPException(status_code=404, detail="策略组不存在")
    group_type = str(group.get("type") or "")
    if group_type != "Selector":
        mode = {"Smart": "智能选路", "LoadBalance": "自动均衡", "URLTest": "自动测速", "Fallback": "故障转移"}.get(group_type, "自动")
        raise HTTPException(status_code=409, detail=f"{_display_name(group_name)}是{mode}组，由 mihomo 自动选择节点，不能手动切换")
    members = [str(item) for item in (group.get("all") or [])]
    if request.name not in members:
        raise HTTPException(status_code=422, detail="目标节点不属于该策略组，请刷新页面后重试")
    affected_ids: list[str] = []
    snapshot_available = True
    if request.reconnect:
        try:
            affected_ids = _affected_connection_ids(await mihomo.get("/connections"), group_name)
        except httpx.HTTPError:
            snapshot_available = False
    try:
        await mihomo.select(group_name, request.name)
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="策略切换失败") from exc
    closed = failed = 0
    if affected_ids:
        closed, failed = await mihomo.close_connections(affected_ids)
    await asyncio.to_thread(
        _record_gateway_event,
        "info",
        "strategy",
        "策略已切换",
        f"{_display_name(group_name)} 现在指向 {_display_name(request.name)}",
        {"group": group_name, "selected": request.name, "closedConnections": closed},
    )
    return {"ok": True, "group": group_name, "selected": request.name, "reconnect": request.reconnect, "affectedConnections": len(affected_ids), "closedConnections": closed, "closeFailures": failed, "snapshotAvailable": snapshot_available, "elapsedMs": round((time.monotonic() - started) * 1000)}


@app.post("/api/strategies/test-delay")
async def test_strategy_delays(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    """Re-run the delay test for every strategy group and return the refreshed payload."""
    try:
        payload = await mihomo.get("/proxies")
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="mihomo 策略接口当前不可用") from exc
    groups = [name for name, data in (payload.get("proxies") or {}).items() if isinstance(data.get("all"), list)]
    if not groups:
        return {"ok": True, "tested": 0, "updated": 0, "elapsedMs": 0, "strategies": await strategy_payload()}
    semaphore = asyncio.Semaphore(6)

    async def test_one(name: str) -> tuple[str, int | None]:
        async with semaphore:
            try:
                return name, await mihomo.test_delay(name, DELIVERY_TEST_URL)
            except httpx.HTTPError:
                return name, None

    started = time.monotonic()
    results = await asyncio.gather(*(test_one(name) for name in groups))
    updated = sum(1 for _, delay in results if delay)
    try:
        fresh = await strategy_payload()
    except httpx.HTTPError:
        fresh = None
    return {
        "ok": True,
        "tested": len(groups),
        "updated": updated,
        "elapsedMs": round((time.monotonic() - started) * 1000),
        "strategies": fresh,
    }


@app.get("/api/github-sync")
async def github_sync_config(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    return await asyncio.to_thread(github_sync.get)


@app.put("/api/github-sync")
async def update_github_sync_config(request: GitHubSyncRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        return await asyncio.to_thread(github_sync.update, request.repo, request.branch, request.path, request.token)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/github-sync/push")
async def github_sync_push(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        rules = await asyncio.to_thread(rule_workspace.custom_rules_snapshot)
        return await github_sync.push(rules)
    except ValueError as exc:
        await asyncio.to_thread(github_sync.record_error, str(exc))
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPStatusError as exc:
        await asyncio.to_thread(github_sync.record_error, f"GitHub API 返回 {exc.response.status_code}")
        raise HTTPException(status_code=502, detail=f"GitHub API 返回 {exc.response.status_code}") from exc
    except httpx.HTTPError as exc:
        await asyncio.to_thread(github_sync.record_error, "GitHub API 暂时无法访问")
        raise HTTPException(status_code=502, detail="GitHub API 暂时无法访问") from exc


@app.post("/api/github-sync/pull")
async def github_sync_pull(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        rules = await github_sync.pull()
        result = await asyncio.to_thread(rule_workspace.replace_custom_rules, rules)
        return {"ok": True, **result}
    except ValueError as exc:
        await asyncio.to_thread(github_sync.record_error, str(exc))
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPStatusError as exc:
        await asyncio.to_thread(github_sync.record_error, f"GitHub API 返回 {exc.response.status_code}")
        raise HTTPException(status_code=502, detail=f"GitHub API 返回 {exc.response.status_code}") from exc
    except httpx.HTTPError as exc:
        await asyncio.to_thread(github_sync.record_error, "GitHub API 暂时无法访问")
        raise HTTPException(status_code=502, detail="GitHub API 暂时无法访问") from exc


@app.get("/api/smart")
async def smart_status(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        payload = await mihomo.smart_status()
        return {"available": True, **payload}
    except (httpx.HTTPError, RuntimeError):
        return {
            "available": False,
            "error": "未检测到 Egresscope 智能内核侧车（127.0.0.1:9091），请确认已切换为 egresscope-mihomo 镜像。",
            "algorithm": "",
            "totalDecisions": 0,
            "totalFailovers": 0,
            "trackedSites": 0,
            "telemetryCount": 0,
            "evaluation": None,
            "groups": [],
        }


@app.post("/api/smart/reset")
async def smart_reset(
    request: SmartResetRequest | None = None,
    _: dict[str, Any] = Depends(admin_user),
) -> dict[str, Any]:
    group = request.group.strip() if request else ""
    try:
        result = await mihomo.smart_reset(group)
    except (httpx.HTTPError, RuntimeError) as exc:
        raise HTTPException(status_code=502, detail="智能选路引擎当前不可用") from exc
    await asyncio.to_thread(
        _record_gateway_event,
        "info",
        "strategy",
        "已重置智能选路学习数据",
        f"已清空{'「' + group + '」' if group else '全部策略组'}的在线学习统计与影子对照计数。",
        {"group": group},
    )
    return {"ok": True, **result}


@app.get("/api/smart/telemetry")
async def smart_telemetry(
    format: str = Query(default="jsonl", pattern="^(jsonl|json)$"),
    _: dict[str, Any] = Depends(admin_user),
) -> Response:
    try:
        body, media_type = await mihomo.smart_telemetry(format)
    except (httpx.HTTPError, RuntimeError) as exc:
        raise HTTPException(status_code=502, detail="智能选路遥测数据当前不可用") from exc
    filename = "egresscope-smart-telemetry.jsonl" if format == "jsonl" else "egresscope-smart-telemetry.json"
    return Response(
        content=body,
        media_type=media_type,
        headers={
            "Cache-Control": "no-store",
            "Content-Disposition": f'attachment; filename="{filename}"',
        },
    )


@app.get("/api/geoip/mmdb")
async def geoip_mmdb_status(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    status = await asyncio.to_thread(geoip_resolver.mmdb_status)
    status["downloadUrl"] = settings.geoip_mmdb_url
    return status


@app.post("/api/geoip/mmdb/download")
async def geoip_mmdb_download(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    """从默认源（jsDelivr 托管的 GeoLite2-City）下载并安装离线地区库。"""
    try:
        info = await asyncio.to_thread(install_mmdb_from_url, settings.geoip_mmdb_url, _mmdb_managed_path)
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="下载离线 GeoIP 库失败，请检查面板容器能否访问 jsDelivr") from exc
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    geoip_resolver.reload()
    await asyncio.to_thread(_record_gateway_event, "info", "system", "GeoIP 地区库已下载", f"离线库已安装：{Path(_mmdb_managed_path).name}", {"size": info.get("size", 0)})
    status = await asyncio.to_thread(geoip_resolver.mmdb_status)
    status["downloadUrl"] = settings.geoip_mmdb_url
    return status


@app.post("/api/geoip/mmdb", status_code=201)
async def geoip_mmdb_upload(request: Request, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    content_type = request.headers.get("content-type") or ""
    if "octet-stream" not in content_type:
        raise HTTPException(status_code=415, detail="请以 application/octet-stream 上传 .mmdb 文件")
    content = await request.body()
    if len(content) > 200 * 1024 * 1024:
        raise HTTPException(status_code=422, detail="GeoIP 库文件不能超过 200 MiB")
    if not content:
        raise HTTPException(status_code=422, detail="上传内容为空")
    path = Path(_mmdb_managed_path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(".mmdb.tmp")
    temporary.write_bytes(content)
    # 先验证新库能被解析，再原子替换；未安装 maxminddb 时跳过校验（容器内有该依赖）。
    try:
        import maxminddb
    except ImportError:
        maxminddb = None
    if maxminddb is not None:
        try:
            probe = maxminddb.open_database(str(temporary))
            probe.close()
        except Exception as exc:
            temporary.unlink(missing_ok=True)
            raise HTTPException(status_code=422, detail="文件不是有效的 MaxMind GeoIP 数据库") from exc
    os.replace(temporary, path)
    os.chmod(path, 0o600)
    geoip_resolver.reload()
    await asyncio.to_thread(_record_gateway_event, "info", "system", "GeoIP 地区库已更新", f"离线库已替换：{path.name}", {"size": len(content)})
    return await asyncio.to_thread(geoip_resolver.mmdb_status)


@app.delete("/api/geoip/mmdb")
async def geoip_mmdb_delete(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    path = Path(_mmdb_managed_path)
    try:
        path.unlink()
    except FileNotFoundError:
        pass
    geoip_resolver.reload()
    return await asyncio.to_thread(geoip_resolver.mmdb_status)


@app.get("/api/rules/workspace")
async def rule_workspace_summary(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        return await asyncio.to_thread(rule_workspace.summary)
    except ValueError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc


@app.post("/api/rules/reset")
async def reset_rule_workspace(_: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        await asyncio.to_thread(rule_workspace.reset)
        return await asyncio.to_thread(rule_workspace.summary)
    except ValueError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc


@app.post("/api/rules/rule-sets", status_code=201)
async def create_rule_set(request: RuleSetRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    payload = request.model_dump()
    try:
        payload["url"] = await _validate_subscription_url(request.url)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    rule_set = await asyncio.to_thread(rule_workspace.add_rule_set, payload)
    return {"ruleSet": rule_set}


@app.patch("/api/rules/rule-sets/{rule_set_id}")
async def update_rule_set(rule_set_id: str, request: RuleSetUpdateRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        updates = request.model_dump(exclude_none=True)
        if "url" in updates:
            updates["url"] = await _validate_subscription_url(str(updates["url"]))
        rule_set = await asyncio.to_thread(rule_workspace.update_rule_set, rule_set_id, updates)
        return {"ruleSet": rule_set}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="规则集不存在") from exc


@app.delete("/api/rules/rule-sets/{rule_set_id}")
async def delete_rule_set(rule_set_id: str, _: dict[str, Any] = Depends(admin_user)) -> dict[str, bool]:
    try:
        await asyncio.to_thread(rule_workspace.delete_rule_set, rule_set_id)
        return {"ok": True}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="规则集不存在") from exc


@app.post("/api/rules/rule-sets/reorder")
async def reorder_rule_sets(request: RuleSetReorderRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        ids = await asyncio.to_thread(rule_workspace.reorder_rule_sets, request.ids)
        return {"ok": True, "ids": ids}
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.post("/api/rules/rule-sets/{rule_set_id}/move")
async def move_rule_set(rule_set_id: str, request: RuleMoveRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        index = await asyncio.to_thread(rule_workspace.move_rule_set, rule_set_id, request.direction)
        return {"ok": True, "index": index}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="规则集不存在") from exc


@app.post("/api/rules/rule-sets/{rule_set_id}/refresh")
async def refresh_rule_set(rule_set_id: str, _: dict[str, Any] = Depends(admin_user)) -> dict[str, bool]:
    try:
        await mihomo.refresh_rule_provider(rule_workspace.provider_id(rule_set_id))
        return {"ok": True}
    except httpx.HTTPStatusError as exc:
        if exc.response.status_code == 404:
            raise HTTPException(status_code=409, detail="该规则集尚未应用到网关") from exc
        raise HTTPException(status_code=502, detail="规则集刷新失败") from exc


@app.post("/api/rules/custom", status_code=201)
async def create_custom_rule(request: CustomRuleRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    rule = await asyncio.to_thread(rule_workspace.add_custom_rule, request.content, request.placement, request.note)
    return {"rule": {**rule, **_parsed_rule(rule["content"])}}


@app.patch("/api/rules/custom/{rule_id}")
async def update_custom_rule(rule_id: str, request: CustomRuleUpdateRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        rule = await asyncio.to_thread(rule_workspace.update_custom_rule, rule_id, request.model_dump(exclude_none=True))
        return {"rule": {**rule, **_parsed_rule(rule["content"])}}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="自定义规则不存在") from exc


@app.delete("/api/rules/custom/{rule_id}")
async def delete_custom_rule(rule_id: str, _: dict[str, Any] = Depends(admin_user)) -> dict[str, bool]:
    try:
        await asyncio.to_thread(rule_workspace.delete_custom_rule, rule_id)
        return {"ok": True}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="自定义规则不存在") from exc


@app.post("/api/rules/custom/{rule_id}/move")
async def move_custom_rule(rule_id: str, request: RuleMoveRequest, _: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        index = await asyncio.to_thread(rule_workspace.move_custom_rule, rule_id, request.direction)
        return {"ok": True, "index": index}
    except KeyError as exc:
        raise HTTPException(status_code=404, detail="自定义规则不存在") from exc


@app.post("/api/rules/apply")
async def apply_rules(admin: dict[str, Any] = Depends(admin_user)) -> dict[str, Any]:
    try:
        result = await rule_workspace.apply()
        await asyncio.to_thread(_record_gateway_event, "info", "rules", "分流规则已应用", "新的规则顺序已热重载到 mihomo。", {"actorId": admin["id"]})
        return result
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    except httpx.HTTPError as exc:
        raise HTTPException(status_code=502, detail="mihomo 拒绝了新规则配置，现有配置保持不变") from exc


def _spa_fallback(full_path: str, static_dir: Path) -> FileResponse:
    """Serve static assets and the app shell, but never mask a mistyped API path.

    The SPA route is a catch-all, so an unknown ``/api/...`` path would
    otherwise be answered with 200 + index.html, hiding real client errors.
    """
    if full_path == "api" or full_path.startswith("api/"):
        raise HTTPException(status_code=404, detail="接口不存在")
    candidate = (static_dir / full_path).resolve()
    if full_path and candidate.is_relative_to(static_dir.resolve()) and candidate.is_file():
        return FileResponse(candidate)
    return FileResponse(static_dir / "index.html")


if settings.static_dir.exists():
    assets = settings.static_dir / "assets"
    if assets.exists():
        app.mount("/assets", StaticFiles(directory=assets), name="assets")

    @app.get("/{full_path:path}")
    async def spa(full_path: str) -> FileResponse:
        return _spa_fallback(full_path, settings.static_dir)
