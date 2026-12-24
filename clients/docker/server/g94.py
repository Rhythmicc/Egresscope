from __future__ import annotations

import asyncio
import datetime
import json
import logging
import os
import platform
import re
import shutil
import sqlite3
import struct
import time
import zlib
from collections.abc import Callable
from contextlib import AbstractContextManager
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlencode, urlparse, urlunparse

try:
    import httpx
except ImportError:  # pragma: no cover - allows pure unit tests without httpx installed
    httpx = None  # type: ignore[assignment]

logger = logging.getLogger("egresscope.g94")

G94_CLIENT_VERSION = "v0.1.23"
G94_SUBSCRIPTION_USER_AGENT = f"mihomo g94nexusd/{G94_CLIENT_VERSION}"
G94_API_USER_AGENT = f"g94nexusd/{G94_CLIENT_VERSION}"
G94_DEFAULT_API_BASE_URL = "https://www.g94cloud.com"
G94_DEFAULT_GATEWAY_URL = "wss://frp.g94cloud.com/tunnel"
G94_LINE_BASE_PORT = 29401
G94_MIXED_LISTEN_ADDR = "127.0.0.1:17894"
G94_CONTROLLER_ADDR = "127.0.0.1:19091"

_LEADING_DECORATION_RE = re.compile(
    r"^[\s\U0001F1E6-\U0001F1FF\U0001F300-\U0001FAFF\u2600-\u27BF\uFE0F\u200D\-_·•|]+"
)
_SHELL_VAR_PATTERNS = {
    "nexus_uuid": re.compile(r"""NEXUS_UUID\s*=\s*["']([^"']+)["']"""),
    "nexus_secret": re.compile(r"""NEXUS_SECRET\s*=\s*["']([^"']+)["']"""),
    "api_base_url": re.compile(r"""API_BASE_URL\s*=\s*["']([^"']+)["']"""),
    "gateway_url": re.compile(r"""GATEWAY_URL\s*=\s*["']([^"']+)["']"""),
    "subscription_url": re.compile(r"""SUBSCRIPTION_URL\s*=\s*["']([^"']+)["']"""),
}
_URL_IN_TEXT_RE = re.compile(r"""https?://[^\s"'<>|;]+""", re.IGNORECASE)


def detect_goarch() -> str:
    machine = platform.machine().lower()
    if machine in {"x86_64", "amd64"}:
        return "amd64"
    if machine in {"aarch64", "arm64"}:
        return "arm64"
    return "amd64"


def is_g94_host(hostname: str | None, api_base_url: str = G94_DEFAULT_API_BASE_URL) -> bool:
    if not hostname:
        return False
    host = hostname.strip().rstrip(".").casefold()
    if host == "g94cloud.com" or host.endswith(".g94cloud.com"):
        return True
    configured_host = (urlparse(api_base_url).hostname or "").strip().rstrip(".").casefold()
    return bool(configured_host and host == configured_host)


def is_g94_subscription_url(url: str, api_base_url: str = G94_DEFAULT_API_BASE_URL) -> bool:
    try:
        parsed = urlparse(url.strip())
    except ValueError:
        return False
    if is_g94_host(parsed.hostname, api_base_url):
        return True
    return "/api/subscription/users/get_subscription" in (parsed.path or "")


def subscription_user_agent(url: str, api_base_url: str = G94_DEFAULT_API_BASE_URL) -> str:
    if is_g94_subscription_url(url, api_base_url):
        return G94_SUBSCRIPTION_USER_AGENT
    return "Egresscope/1.0"


def mantle_nodes_url_for(subscription_url: str) -> str | None:
    try:
        parsed = urlparse(subscription_url.strip())
    except ValueError:
        return None
    if parsed.scheme not in {"http", "https"} or not parsed.hostname:
        return None
    query = parse_qs(parsed.query, keep_blank_values=False)
    tokens = query.get("token") or []
    if not tokens or not tokens[0].strip():
        return None
    new_query = urlencode({"token": tokens[0].strip()})
    return urlunparse((parsed.scheme, parsed.netloc, "/api/subscription/users/get_mantle_nodes", "", new_query, ""))


def extract_install_script_url(value: str) -> str:
    raw = (value or "").strip()
    if not raw:
        raise ValueError("请输入 G94 安装命令或 install.sh 链接")
    match = _URL_IN_TEXT_RE.search(raw)
    url = match.group(0) if match else raw
    parsed = urlparse(url)
    if parsed.scheme not in {"http", "https"} or not parsed.hostname:
        raise ValueError("未识别到有效的 HTTP/HTTPS 安装脚本链接")
    return url


def parse_install_script(script_text: str) -> dict[str, str]:
    extracted: dict[str, str] = {}
    for key, pattern in _SHELL_VAR_PATTERNS.items():
        match = pattern.search(script_text or "")
        if match:
            extracted[key] = match.group(1).strip()
    if not extracted.get("nexus_uuid") or not extracted.get("nexus_secret"):
        raise ValueError("安装脚本中缺少 NEXUS_UUID 或 NEXUS_SECRET")
    if not extracted.get("subscription_url"):
        raise ValueError("安装脚本中缺少 SUBSCRIPTION_URL")
    extracted.setdefault("api_base_url", G94_DEFAULT_API_BASE_URL)
    extracted.setdefault("gateway_url", G94_DEFAULT_GATEWAY_URL)
    return extracted


def mantle_key(name: str) -> str:
    cleaned = _LEADING_DECORATION_RE.sub("", (name or "").strip()).strip()
    return re.sub(r"\s+", " ", cleaned)


def parse_mantle_nodes_response(content: bytes) -> list[dict[str, Any]]:
    try:
        payload = json.loads(content.decode("utf-8-sig", "replace"))
    except json.JSONDecodeError as exc:
        raise ValueError("G94 Mantle 节点接口返回了无效的 JSON") from exc
    if isinstance(payload, dict):
        items = payload.get("data") if isinstance(payload.get("data"), list) else payload.get("proxies")
    elif isinstance(payload, list):
        items = payload
    else:
        items = None
    if not isinstance(items, list):
        return []
    result: list[dict[str, Any]] = []
    for raw in items:
        if not isinstance(raw, dict):
            continue
        if str(raw.get("type") or "").lower().strip() != "mantle":
            continue
        name = str(raw.get("name") or "").strip()
        server = str(raw.get("server") or "").strip()
        try:
            port = int(raw.get("port") or 0)
        except (TypeError, ValueError):
            continue
        if not name or not server or not (1 <= port <= 65535):
            continue
        result.append({**raw, "name": name, "type": "mantle", "server": server, "port": port})
    return result


def merge_g94_mantle_nodes(
    sub_nodes: list[dict[str, Any]],
    mantle_nodes: list[dict[str, Any]],
    listen_host: str = "127.0.0.1",
    base_port: int = G94_LINE_BASE_PORT,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Merge G94 get_subscription nodes with get_mantle_nodes.

    Returns (mihomo_socks5_nodes, resolved_mantle_nodes).
    Each mantle node is assigned a local SOCKS5 listener port on 127.0.0.1 so
    mihomo can route to it using standard socks5 while mantle-core handles the
    upstream Mantle TLS/X25519/mux protocol.
    """
    if not mantle_nodes:
        return sub_nodes, []

    by_key: dict[str, dict[str, Any]] = {}
    for item in mantle_nodes:
        key = mantle_key(str(item.get("name") or ""))
        if key and key not in by_key:
            by_key[key] = item

    matched_keys: set[str] = set()
    mihomo_nodes: list[dict[str, Any]] = []
    resolved_mantle: list[dict[str, Any]] = []

    for node in sub_nodes:
        display_name = str(node.get("name") or "").strip()
        key = mantle_key(display_name)
        mantle = by_key.get(key)
        if mantle is None:
            mihomo_nodes.append(node)
            continue
        matched_keys.add(key)
        local_port = base_port + len(resolved_mantle)
        resolved_mantle.append(
            {
                **mantle,
                "name": display_name,
                "local_port": local_port,
            }
        )
        mihomo_nodes.append(
            {
                "name": display_name,
                "type": "socks5",
                "server": listen_host,
                "port": local_port,
                "udp": bool(mantle.get("udp", True)),
            }
        )

    for item in mantle_nodes:
        raw_name = str(item.get("name") or "").strip()
        key = mantle_key(raw_name)
        if not key or key in matched_keys:
            continue
        matched_keys.add(key)
        local_port = base_port + len(resolved_mantle)
        resolved_mantle.append(
            {
                **item,
                "name": raw_name,
                "local_port": local_port,
            }
        )
        mihomo_nodes.append(
            {
                "name": raw_name,
                "type": "socks5",
                "server": listen_host,
                "port": local_port,
                "udp": bool(item.get("udp", True)),
            }
        )

    return mihomo_nodes, resolved_mantle


def build_mcidx(
    mantle_nodes: list[dict[str, Any]],
    controller: str = G94_CONTROLLER_ADDR,
    listen_host: str = "127.0.0.1",
    base_port: int = G94_LINE_BASE_PORT,
) -> bytes:
    """Compile a valid MCIDX v1 binary index for `mantle-core run -index`."""
    proxies: list[dict[str, Any]] = []
    listeners: list[dict[str, Any]] = []
    for idx, node in enumerate(mantle_nodes):
        local_port = int(node.get("local_port") or (base_port + idx))
        clean_proxy = {
            k: v
            for k, v in node.items()
            if k not in {"local_port"}
        }
        clean_proxy["type"] = "mantle"
        proxies.append(clean_proxy)
        listeners.append(
            {
                "name": f"line-{idx}",
                "listen": listen_host,
                "port": local_port,
                "proxy": str(node["name"]),
            }
        )

    meta = {
        "version": 1,
        "built_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "source": "egresscope-g94",
        "proxies": proxies,
        "groups": [],
        "targets": ["DIRECT", "REJECT"],
        "tables": [{"name": "main", "rules": 1, "first_resolve": -1, "match_all": 0}],
        "dns": {
            "enable": False,
            "ipv6": False,
            "enhanced_mode": "fake-ip",
            "fake_ip_range": "198.18.0.1/15",
            "default_nameserver": ["223.5.5.5", "119.29.29.29"],
            "nameserver": ["https://223.5.5.5/dns-query"],
            "policy_table": -1,
            "filter_table": -1,
        },
        "stats": {"domain_keys": 0, "ip_ranges": 0},
        "mode": "rule",
        "controller": controller,
        "listeners": listeners,
    }
    meta_bytes = json.dumps(meta, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    domains_bytes = struct.pack("<Q", 16) + (b"\x00" * 192)
    sections = [
        (1, meta_bytes),
        (2, domains_bytes),
        (0x1000, struct.pack("<H", 0)),
        (0x2000, b""),
        (0x2001, b""),
        (0x2002, b""),
        (0x2003, b""),
    ]
    num_sec = len(sections)
    header_size = 16 + num_sec * 24
    aligned_start = (header_size + 7) & ~7
    dir_entries: list[bytes] = []
    body = bytearray(aligned_start - header_size)
    for sec_id, data in sections:
        cur_off = header_size + len(body)
        dir_entries.append(struct.pack("<IIQQ", sec_id, 0, cur_off, len(data)))
        body.extend(data)
        pad = ((header_size + len(body) + 7) & ~7) - (header_size + len(body))
        if pad:
            body.extend(b"\x00" * pad)
    return b"MCIDX\x00\x01\x00" + struct.pack("<II", num_sec, 0) + b"".join(dir_entries) + bytes(body)


def extract_mantle_core_from_nexusd(nexusd_bytes: bytes) -> bytes:
    """Extract the embedded gzipped mantle-core ELF from nexusd's go:embed assets."""
    for match in re.finditer(b"\x1f\x8b\x08", nexusd_bytes):
        try:
            decompressor = zlib.decompressobj(16 + zlib.MAX_WBITS)
            payload = decompressor.decompress(nexusd_bytes[match.start() :])
        except zlib.error:
            continue
        if payload.startswith(b"\x7fELF") and b"line port listening on" in payload:
            return payload
    raise ValueError("无法从 nexusd 客户端二进制中提取内嵌的 mantle-core 内核")


def inject_g94_direct_rules(
    config: dict[str, Any],
    api_base_url: str = G94_DEFAULT_API_BASE_URL,
    gateway_url: str = G94_DEFAULT_GATEWAY_URL,
    mantle_nodes: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Ensure G94 control-plane and Mantle server hosts bypass mihomo TUN & Fake-IP."""
    direct_Rules: list[str] = ["DOMAIN-SUFFIX,g94cloud.com,DIRECT"]
    extra_hosts: set[str] = set()
    for url in (api_base_url, gateway_url):
        host = (urlparse(url).hostname or "").strip().rstrip(".")
        if host and not is_g94_host(host):
            extra_hosts.add(host)
    for node in mantle_nodes or []:
        server = str(node.get("server") or "").strip().rstrip(".")
        if server and not is_g94_host(server):
            extra_hosts.add(server)
    for host in sorted(extra_hosts):
        if re.match(r"^\d+\.\d+\.\d+\.\d+$", host):
            direct_Rules.append(f"IP-CIDR,{host}/32,DIRECT,no-resolve")
        elif ":" not in host:
            direct_Rules.append(f"DOMAIN,{host},DIRECT")

    existing_rules = [str(item) for item in (config.get("rules") or [])]
    existing_set = set(existing_rules)
    prepended = [rule for rule in direct_Rules if rule not in existing_set]
    if prepended:
        config["rules"] = [*prepended, *existing_rules]

    dns = config.get("dns")
    if isinstance(dns, dict):
        fake_filter = [str(item) for item in (dns.get("fake-ip-filter") or [])]
        for pattern in ("+.g94cloud.com", "g94cloud.com", *sorted(extra_hosts)):
            if pattern not in fake_filter:
                fake_filter.append(pattern)
        dns["fake-ip-filter"] = fake_filter
    return config


class G94Store:
    def __init__(self, db_factory: Callable[[], AbstractContextManager[sqlite3.Connection]]) -> None:
        self._db = db_factory

    def _row(self) -> sqlite3.Row | None:
        with self._db() as connection:
            return connection.execute("SELECT * FROM g94_settings WHERE id = 1").fetchone()

    def get_raw(self) -> dict[str, Any]:
        row = self._row()
        if row is None:
            return {
                "enabled": False,
                "tunnelEnabled": True,
                "apiBaseUrl": G94_DEFAULT_API_BASE_URL,
                "gatewayUrl": G94_DEFAULT_GATEWAY_URL,
                "nexusUuid": "",
                "nexusSecret": "",
                "subscriptionUrl": "",
                "subscriptionId": "",
                "mantleNodes": [],
                "lastSyncAt": None,
                "lastError": "",
                "updatedAt": 0,
            }
        try:
            mantle_nodes = json.loads(row["mantle_nodes_json"] or "[]")
            if not isinstance(mantle_nodes, list):
                mantle_nodes = []
        except json.JSONDecodeError:
            mantle_nodes = []
        return {
            "enabled": bool(row["enabled"]),
            "tunnelEnabled": bool(row["tunnel_enabled"]),
            "apiBaseUrl": str(row["api_base_url"] or G94_DEFAULT_API_BASE_URL),
            "gatewayUrl": str(row["gateway_url"] or G94_DEFAULT_GATEWAY_URL),
            "nexusUuid": str(row["nexus_uuid"] or ""),
            "nexusSecret": str(row["nexus_secret"] or ""),
            "subscriptionUrl": str(row["subscription_url"] or ""),
            "subscriptionId": str(row["subscription_id"] or ""),
            "mantleNodes": mantle_nodes,
            "lastSyncAt": row["last_sync_at"],
            "lastError": str(row["last_error"] or ""),
            "updatedAt": int(row["updated_at"] or 0),
        }

    def is_gateway_active(self) -> bool:
        """Return whether a G94 subscription is currently active in the gateway pool or active gateway combo."""
        raw = self.get_raw()
        g94_sub_id = raw["subscriptionId"]
        api_base_url = raw["apiBaseUrl"]
        with self._db() as connection:
            sub_rows = connection.execute(
                "SELECT id, url FROM subscriptions WHERE gateway_enabled = 1"
            ).fetchall()
            if sub_rows:
                for sub_row in sub_rows:
                    if g94_sub_id and str(sub_row["id"]) == g94_sub_id:
                        return True
                    if is_g94_subscription_url(str(sub_row["url"] or ""), api_base_url):
                        return True
                return False

            combo_row = connection.execute(
                "SELECT subscription_ids FROM rotation_combos WHERE enabled = 1 AND gateway_enabled = 1 LIMIT 1"
            ).fetchone()
            if combo_row is not None:
                try:
                    sub_ids = [str(item) for item in json.loads(combo_row["subscription_ids"] or "[]") if item]
                except json.JSONDecodeError:
                    sub_ids = []
                if not sub_ids:
                    return False
                if g94_sub_id and g94_sub_id in sub_ids:
                    return True
                placeholders = ",".join("?" for _ in sub_ids)
                rows = connection.execute(
                    f"SELECT url FROM subscriptions WHERE id IN ({placeholders})",
                    sub_ids,
                ).fetchall()
                return any(is_g94_subscription_url(str(r["url"] or ""), api_base_url) for r in rows)
        return False

    def get_public(self) -> dict[str, Any]:
        raw = self.get_raw()
        gateway_active = self.is_gateway_active()
        sub_url = raw["subscriptionUrl"]
        parsed_sub = urlparse(sub_url) if sub_url else None
        masked_sub = (
            f"{parsed_sub.scheme}://{parsed_sub.hostname}/••••"
            if parsed_sub and parsed_sub.scheme and parsed_sub.hostname
            else ""
        )
        return {
            "enabled": raw["enabled"],
            "tunnelEnabled": raw["tunnelEnabled"],
            "gatewayActive": gateway_active,
            "configured": bool(raw["nexusUuid"] and raw["nexusSecret"]),
            "apiBaseUrl": raw["apiBaseUrl"],
            "gatewayUrl": raw["gatewayUrl"],
            "nexusUuid": raw["nexusUuid"],
            "secretConfigured": bool(raw["nexusSecret"]),
            "subscriptionUrlConfigured": bool(sub_url),
            "maskedSubscriptionUrl": masked_sub,
            "subscriptionId": raw["subscriptionId"],
            "mantleNodeCount": len(raw["mantleNodes"]),
            "mantleNodes": [
                {
                    "name": str(node.get("name") or ""),
                    "server": str(node.get("server") or ""),
                    "port": int(node.get("port") or 0),
                    "localPort": int(node.get("local_port") or (G94_LINE_BASE_PORT + idx)),
                    "mode": str(node.get("mode") or "borrowed"),
                }
                for idx, node in enumerate(raw["mantleNodes"])
            ],
            "lastSyncAt": raw["lastSyncAt"],
            "lastError": raw["lastError"],
            "updatedAt": raw["updatedAt"],
        }

    def save(
        self,
        *,
        enabled: bool | None = None,
        tunnel_enabled: bool | None = None,
        api_base_url: str | None = None,
        gateway_url: str | None = None,
        nexus_uuid: str | None = None,
        nexus_secret: str | None = None,
        subscription_url: str | None = None,
        subscription_id: str | None = None,
        mantle_nodes: list[dict[str, Any]] | None = None,
        last_sync_at: int | None = None,
        last_error: str | None = None,
    ) -> dict[str, Any]:
        current = self.get_raw()
        now = int(time.time())
        next_enabled = current["enabled"] if enabled is None else bool(enabled)
        next_tunnel = current["tunnelEnabled"] if tunnel_enabled is None else bool(tunnel_enabled)
        next_api = (api_base_url.strip().rstrip("/") if api_base_url is not None else current["apiBaseUrl"]) or G94_DEFAULT_API_BASE_URL
        next_gw = (gateway_url.strip() if gateway_url is not None else current["gatewayUrl"]) or G94_DEFAULT_GATEWAY_URL
        next_uuid = nexus_uuid.strip() if nexus_uuid is not None else current["nexusUuid"]
        next_secret = nexus_secret.strip() if nexus_secret is not None else current["nexusSecret"]
        next_sub_url = subscription_url.strip() if subscription_url is not None else current["subscriptionUrl"]
        next_sub_id = subscription_id.strip() if subscription_id is not None else current["subscriptionId"]
        next_nodes = mantle_nodes if mantle_nodes is not None else current["mantleNodes"]
        next_sync = last_sync_at if last_sync_at is not None else current["lastSyncAt"]
        next_err = last_error[:500] if last_error is not None else current["lastError"]

        with self._db() as connection:
            connection.execute(
                """
                INSERT INTO g94_settings(
                    id, enabled, tunnel_enabled, api_base_url, gateway_url,
                    nexus_uuid, nexus_secret, subscription_url, subscription_id,
                    mantle_nodes_json, last_sync_at, last_error, updated_at
                ) VALUES(1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(id) DO UPDATE SET
                    enabled = excluded.enabled,
                    tunnel_enabled = excluded.tunnel_enabled,
                    api_base_url = excluded.api_base_url,
                    gateway_url = excluded.gateway_url,
                    nexus_uuid = excluded.nexus_uuid,
                    nexus_secret = excluded.nexus_secret,
                    subscription_url = excluded.subscription_url,
                    subscription_id = excluded.subscription_id,
                    mantle_nodes_json = excluded.mantle_nodes_json,
                    last_sync_at = excluded.last_sync_at,
                    last_error = excluded.last_error,
                    updated_at = excluded.updated_at
                """,
                (
                    int(next_enabled),
                    int(next_tunnel),
                    next_api,
                    next_gw,
                    next_uuid,
                    next_secret,
                    next_sub_url,
                    next_sub_id,
                    json.dumps(next_nodes, ensure_ascii=False, separators=(",", ":")),
                    next_sync,
                    next_err,
                    now,
                ),
            )
        return self.get_public()


class G94Supervisor:
    """Supervises official G94 `mantle-core` (local line listeners) and `nexusd` (cloud tunnel)."""

    def __init__(
        self,
        store: G94Store,
        data_dir: Path,
        controller_url: str,
        controller_secret: str,
    ) -> None:
        self.store = store
        self.work_dir = data_dir / "g94"
        self.bin_dir = self.work_dir / "bin"
        self.core_dir = self.work_dir / "core"
        self.state_dir = self.work_dir / "state"
        self.nexusd_path = self.bin_dir / "nexusd"
        self.mantle_path = self.bin_dir / "mantle-core"
        self.mci_path = self.work_dir / "config.mci"
        self.nexus_conf_path = self.work_dir / "nexus.conf"
        self.controller_url = controller_url
        self.controller_secret = controller_secret
        self._lock = asyncio.Lock()
        self._mantle_proc: asyncio.subprocess.Process | None = None
        self._nexusd_proc: asyncio.subprocess.Process | None = None
        self._mantle_config_hash: str = ""
        self._nexusd_config_hash: str = ""
        self._tunnel_state: str = "stopped"
        self._tunnel_message: str = ""
        self._secret_registered: bool = False
        self._stopping: bool = False
        self._watch_tasks: set[asyncio.Task[Any]] = set()

    def _controller_port(self) -> int:
        """Point nexusd tunnel to mantle-core's own controller (19091), never to mihomo (9090)."""
        try:
            _, port_str = G94_CONTROLLER_ADDR.rsplit(":", 1)
            return int(port_str)
        except ValueError:
            return 19091

    def status(self) -> dict[str, Any]:
        public = self.store.get_public()
        mantle_running = self._mantle_proc is not None and self._mantle_proc.returncode is None
        nexusd_running = self._nexusd_proc is not None and self._nexusd_proc.returncode is None
        return {
            **public,
            "runtime": {
                "mantleRunning": mantle_running,
                "mantlePid": self._mantle_proc.pid if mantle_running and self._mantle_proc else None,
                "nexusdRunning": nexusd_running,
                "nexusdPid": self._nexusd_proc.pid if nexusd_running and self._nexusd_proc else None,
                "tunnelState": self._tunnel_state if nexusd_running else "stopped",
                "tunnelMessage": self._tunnel_message,
                "secretRegistered": self._secret_registered,
                "binariesReady": self.mantle_path.is_file() and self.nexusd_path.is_file(),
            },
        }

    async def ensure_binaries(self, api_base_url: str, nexus_uuid: str, nexus_secret: str) -> None:
        self.bin_dir.mkdir(parents=True, exist_ok=True)
        self.core_dir.mkdir(parents=True, exist_ok=True)
        self.state_dir.mkdir(parents=True, exist_ok=True)

        if self.mantle_path.is_file() and self.nexusd_path.is_file():
            if self.mantle_path.stat().st_size > 1_000_000 and self.nexusd_path.stat().st_size > 1_000_000:
                return

        seed_dir = Path(os.getenv("EGRESSCOPE_G94_SEED_DIR", "/opt/g94-seed"))
        for candidate_dir in (seed_dir, Path.home() / "g94-test"):
            seed_nexusd = candidate_dir / "nexusd"
            seed_mantle = candidate_dir / "mantle-core"
            if seed_nexusd.is_file() and seed_nexusd.stat().st_size > 1_000_000 and not self.nexusd_path.is_file():
                shutil.copy2(seed_nexusd, self.nexusd_path)
                os.chmod(self.nexusd_path, 0o755)
            if seed_mantle.is_file() and seed_mantle.stat().st_size > 1_000_000 and not self.mantle_path.is_file():
                shutil.copy2(seed_mantle, self.mantle_path)
                os.chmod(self.mantle_path, 0o755)

        if self.nexusd_path.is_file() and not self.mantle_path.is_file():
            nexusd_bytes = await asyncio.to_thread(self.nexusd_path.read_bytes)
            mantle_bytes = await asyncio.to_thread(extract_mantle_core_from_nexusd, nexusd_bytes)
            await asyncio.to_thread(self._atomic_write_executable, self.mantle_path, mantle_bytes)
            return

        if self.mantle_path.is_file() and self.nexusd_path.is_file():
            return

        if not nexus_uuid or not nexus_secret:
            raise ValueError("尚未配置 G94 凭据且本地未找到预置的 mantle-core 内核二进制")

        arch = detect_goarch()
        query = urlencode(
            {
                "nexus_uuid": nexus_uuid,
                "nexus_secret": nexus_secret,
                "arch": arch,
                "version": "latest",
            }
        )
        download_url = f"{api_base_url.rstrip('/')}/api/nexus/manage/client/download?{query}"
        async with httpx.AsyncClient(
            timeout=httpx.Timeout(60, connect=15),
            follow_redirects=True,
            trust_env=False,
            headers={"User-Agent": G94_API_USER_AGENT},
        ) as client:
            response = await client.get(download_url)
            if response.status_code >= 400:
                raise ValueError(f"下载 G94 客户端失败（HTTP {response.status_code}）")
            nexusd_bytes = response.content

        if not nexusd_bytes.startswith(b"\x7fELF"):
            raise ValueError("下载的 G94 客户端不是有效的 ELF 可执行文件")
        mantle_bytes = await asyncio.to_thread(extract_mantle_core_from_nexusd, nexusd_bytes)
        await asyncio.to_thread(self._atomic_write_executable, self.nexusd_path, nexusd_bytes)
        await asyncio.to_thread(self._atomic_write_executable, self.mantle_path, mantle_bytes)

    @staticmethod
    def _atomic_write_executable(path: Path, content: bytes) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(".tmp")
        tmp.write_bytes(content)
        os.chmod(tmp, 0o755)
        os.replace(tmp, path)

    async def register_clash_secret(self, api_base_url: str, nexus_uuid: str, nexus_secret: str) -> bool:
        if not nexus_uuid or not nexus_secret:
            return False
        url = f"{api_base_url.rstrip('/')}/api/nexus/manage/update_clash_secret"
        try:
            async with httpx.AsyncClient(
                timeout=httpx.Timeout(12, connect=6),
                trust_env=False,
                headers={"User-Agent": G94_API_USER_AGENT},
            ) as client:
                response = await client.post(
                    url,
                    json={
                        "nexus_uuid": nexus_uuid,
                        "nexus_secret": nexus_secret,
                        "new_clash_secret": "",
                    },
                )
                self._secret_registered = response.status_code < 300
                return self._secret_registered
        except httpx.HTTPError:
            logger.warning("failed to register controller secret with G94 panel", exc_info=True)
            self._secret_registered = False
            return False

    async def sync(self, force_active: bool = False) -> dict[str, Any]:
        async with self._lock:
            raw = await asyncio.to_thread(self.store.get_raw)
            gateway_active = force_active or await asyncio.to_thread(self.store.is_gateway_active)
            mantle_nodes = raw["mantleNodes"]
            want_mantle = bool(gateway_active and raw["enabled"] and mantle_nodes)
            want_tunnel = bool(gateway_active and raw["enabled"] and raw["tunnelEnabled"] and raw["nexusUuid"] and raw["nexusSecret"])

            if not want_mantle and not want_tunnel:
                await self._stop_mantle()
                await self._stop_nexusd()
                if not gateway_active and raw["enabled"]:
                    self._tunnel_message = "当前网关未使用 G94 节点源，已自动休眠"
                return self.status()

            try:
                await self.ensure_binaries(raw["apiBaseUrl"], raw["nexusUuid"], raw["nexusSecret"])
            except Exception as exc:
                await asyncio.to_thread(self.store.save, last_error=str(exc))
                raise

            if want_mantle:
                await self._ensure_mantle(mantle_nodes)
            else:
                await self._stop_mantle()

            if want_tunnel:
                await self.register_clash_secret(raw["apiBaseUrl"], raw["nexusUuid"], raw["nexusSecret"])
                await self._ensure_nexusd(raw)
            else:
                await self._stop_nexusd()

            await asyncio.to_thread(self.store.save, last_error="")
            return self.status()

    async def _ensure_mantle(self, mantle_nodes: list[dict[str, Any]]) -> None:
        mci_bytes = await asyncio.to_thread(build_mcidx, mantle_nodes)
        config_hash = f"{len(mantle_nodes)}:{hash(mci_bytes)}"
        running = self._mantle_proc is not None and self._mantle_proc.returncode is None
        if running and config_hash == self._mantle_config_hash:
            return
        await self._stop_mantle()
        await asyncio.to_thread(self._write_private_file, self.mci_path, mci_bytes)
        self._mantle_proc = await asyncio.create_subprocess_exec(
            str(self.mantle_path),
            "run",
            "-index",
            str(self.mci_path),
            "-listen",
            G94_MIXED_LISTEN_ADDR,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        self._mantle_config_hash = config_hash
        self._spawn_watcher(self._watch_mantle(self._mantle_proc))
        await asyncio.sleep(0.25)
        if self._mantle_proc.returncode is not None:
            output = ""
            if self._mantle_proc.stdout:
                output = (await self._mantle_proc.stdout.read()).decode("utf-8", "replace").strip()
            raise ValueError(f"mantle-core 启动失败：{output or self._mantle_proc.returncode}")

    async def _ensure_nexusd(self, raw: dict[str, Any]) -> None:
        conf_lines = [
            "enabled=1",
            "core_enabled=0",
            f"core_dir={self.core_dir}",
            "client_autoupdate=0",
            "backend=openclash",
            f"nexus_uuid={raw['nexusUuid']}",
            f"nexus_secret={raw['nexusSecret']}",
            f"api_base_url={raw['apiBaseUrl']}",
            f"gateway_url={raw['gatewayUrl']}",
            f"subscription_url={raw['subscriptionUrl']}",
            f"controller_port={self._controller_port()}",
            "controller_secret=",
        ]
        conf_bytes = ("\n".join(conf_lines) + "\n").encode("utf-8")
        conf_hash = str(hash(conf_bytes))
        running = self._nexusd_proc is not None and self._nexusd_proc.returncode is None
        if running and conf_hash == self._nexusd_config_hash:
            return
        await self._stop_nexusd()
        await asyncio.to_thread(self._write_private_file, self.nexus_conf_path, conf_bytes)
        env = dict(os.environ)
        env["G94NEXUS_CONFIG"] = str(self.nexus_conf_path)
        self._tunnel_state = "connecting"
        self._tunnel_message = "正在连接 G94 隧道网关…"
        self._nexusd_proc = await asyncio.create_subprocess_exec(
            str(self.nexusd_path),
            "run",
            env=env,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        self._nexusd_config_hash = conf_hash
        self._spawn_watcher(self._watch_nexusd(self._nexusd_proc))

    @staticmethod
    def _write_private_file(path: Path, content: bytes) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(path.suffix + ".tmp")
        tmp.write_bytes(content)
        os.chmod(tmp, 0o600)
        os.replace(tmp, path)

    def _spawn_watcher(self, coro: Any) -> None:
        task = asyncio.create_task(coro)
        self._watch_tasks.add(task)
        task.add_done_callback(self._watch_tasks.discard)

    async def _watch_mantle(self, proc: asyncio.subprocess.Process) -> None:
        if proc.stdout:
            while True:
                line = await proc.stdout.readline()
                if not line:
                    break
                text = line.decode("utf-8", "replace").strip()
                if text:
                    logger.debug("mantle-core: %s", text)
        await proc.wait()

    async def _watch_nexusd(self, proc: asyncio.subprocess.Process) -> None:
        if proc.stdout:
            while True:
                line = await proc.stdout.readline()
                if not line:
                    break
                text = line.decode("utf-8", "replace").strip()
                if "tunnel established" in text:
                    self._tunnel_state = "connected"
                    self._tunnel_message = "G94 云端管理隧道已连接"
                elif "tunnel disconnected" in text:
                    self._tunnel_state = "reconnecting"
                    self._tunnel_message = text[:200]
                elif "gateway rejected login" in text:
                    self._tunnel_state = "error"
                    self._tunnel_message = "G94 网关拒绝了隧道鉴权"
        await proc.wait()
        if self._nexusd_proc is proc:
            self._tunnel_state = "stopped"

    async def _stop_mantle(self) -> None:
        proc = self._mantle_proc
        self._mantle_proc = None
        self._mantle_config_hash = ""
        if proc is not None and proc.returncode is None:
            proc.terminate()
            try:
                await asyncio.wait_for(proc.wait(), timeout=3)
            except asyncio.TimeoutError:
                proc.kill()
                await proc.wait()

    async def _stop_nexusd(self) -> None:
        proc = self._nexusd_proc
        self._nexusd_proc = None
        self._nexusd_config_hash = ""
        self._tunnel_state = "stopped"
        if proc is not None and proc.returncode is None:
            proc.terminate()
            try:
                await asyncio.wait_for(proc.wait(), timeout=3)
            except asyncio.TimeoutError:
                proc.kill()
                await proc.wait()

    async def close(self) -> None:
        self._stopping = True
        async with self._lock:
            await self._stop_mantle()
            await self._stop_nexusd()
        for task in list(self._watch_tasks):
            task.cancel()
        if self._watch_tasks:
            await asyncio.gather(*self._watch_tasks, return_exceptions=True)
