from __future__ import annotations

import hashlib
import re
from collections import defaultdict
from typing import Any, Callable
from urllib.parse import urlparse

import yaml

from .geoip import COUNTRY_CODES, COUNTRY_FLAGS, ENGLISH_COUNTRY_NAMES, city_of, country_of_city
from .subscription_ai import MAX_NODE_NAME_LENGTH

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

_LEADING_FLAG_RE = re.compile(r"^([\U0001F1E6-\U0001F1FF]{2})\s*")
_CONTROL_CHAR_RE = re.compile(r"[\x00-\x1f\x7f]")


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


def _normalize_anytls_idle_opts(node: dict[str, Any]) -> None:
    if node.get("type") != "anytls":
        return
    disable_reuse = node.get("disable-reuse")
    if isinstance(disable_reuse, bool) and disable_reuse:
        return
    if isinstance(disable_reuse, str) and disable_reuse.strip().lower() in {"1", "true", "yes", "on"}:
        return
    try:
        check_interval = int(node.get("idle-session-check-interval") or 0)
    except (TypeError, ValueError):
        check_interval = 0
    if check_interval <= 5 or check_interval > 8:
        check_interval = 6
    try:
        idle_timeout = int(node.get("idle-session-timeout") or 0)
    except (TypeError, ValueError):
        idle_timeout = 0
    if idle_timeout <= 5 or idle_timeout > 8:
        idle_timeout = 8
    node["idle-session-check-interval"] = check_interval
    node["idle-session-timeout"] = idle_timeout
    node["min-idle-session"] = 0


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
        _normalize_anytls_idle_opts(node)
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


def _delivery_region_policy(region: str) -> str:
    return f"{REGION_EMOJIS.get(region, '🌐')} {region}"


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
    result = [(region, grouped.pop(region)) for region in COUNTRY_FLAGS if grouped.get(region)]
    result.extend((region, names) for region, names in sorted(grouped.items()) if names)
    if other:
        result.append(("其他", other))
    return result


def _rule_provider_ext(fmt: str) -> str:
    return {"mrs": ".mrs", "yaml": ".yaml"}.get(str(fmt or "text").lower(), ".txt")


def render_clash_delivery(
    name: str,
    nodes: list[dict[str, Any]],
    rule_sets_loader: Callable[[], list[dict[str, Any]]],
) -> str:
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
    for item in rule_sets_loader():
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
    normalized_nodes: list[dict[str, Any]] = []
    for node in nodes:
        copy = dict(node)
        _normalize_anytls_idle_opts(copy)
        normalized_nodes.append(copy)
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
        "proxies": normalized_nodes,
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


def render_surge_delivery(
    name: str,
    nodes: list[dict[str, Any]],
    rule_sets_loader: Callable[[], list[dict[str, Any]]],
    managed_url: str | None = None,
) -> str:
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
        for item in rule_sets_loader()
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
    """Merge node lists from (sub_id, provider_name, nodes) tuples."""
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
            _normalize_anytls_idle_opts(clean)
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
            _normalize_anytls_idle_opts(clean_node)
            resolved.append(clean_node)
            by_sub[sid].append(final_name)

    return resolved, dict(by_sub)
