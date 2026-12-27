from __future__ import annotations

import hashlib
import hmac
import json
import secrets
import sqlite3
import threading
import time
from typing import Any, Callable, ContextManager


DatabaseFactory = Callable[[], ContextManager[sqlite3.Connection]]

AGENT_SETTINGS_KEY = "agent_access"
AGENT_TOKEN_PREFIX = "ega_"


class AgentAuthError(Exception):
    def __init__(self, status_code: int, code: str, detail: str) -> None:
        super().__init__(detail)
        self.status_code = status_code
        self.code = code
        self.detail = detail


class AgentAccessStore:
    """Manage scoped AI Agent Bearer tokens and tiered permission flags in app_settings."""

    def __init__(self, database: DatabaseFactory) -> None:
        self._database = database
        self._lock = threading.Lock()
        self._last_touch_ts = 0.0

    @staticmethod
    def _default_record() -> dict[str, Any]:
        return {
            "enabled": True,
            "allowHighRisk": False,
            "autoRollback": True,
            "tokenHash": "",
            "tokenPrefix": "",
            "createdAt": None,
            "lastUsedAt": None,
        }

    def _load_raw(self, connection: sqlite3.Connection) -> dict[str, Any]:
        row = connection.execute(
            "SELECT value FROM app_settings WHERE key = ?",
            (AGENT_SETTINGS_KEY,),
        ).fetchone()
        base = self._default_record()
        if not row:
            return base
        try:
            parsed = json.loads(str(row["value"]))
            if isinstance(parsed, dict):
                base["enabled"] = bool(parsed.get("enabled", True))
                base["allowHighRisk"] = bool(parsed.get("allowHighRisk", False))
                base["autoRollback"] = bool(parsed.get("autoRollback", True))
                base["tokenHash"] = str(parsed.get("tokenHash") or "")
                base["tokenPrefix"] = str(parsed.get("tokenPrefix") or "")
                base["createdAt"] = parsed.get("createdAt")
                base["lastUsedAt"] = parsed.get("lastUsedAt")
        except (TypeError, ValueError, json.JSONDecodeError):
            pass
        return base

    def _save_raw(self, connection: sqlite3.Connection, record: dict[str, Any]) -> None:
        now = int(time.time())
        connection.execute(
            """
            INSERT INTO app_settings(key, value, updated_at)
            VALUES(?, ?, ?)
            ON CONFLICT(key) DO UPDATE SET
                value = excluded.value,
                updated_at = excluded.updated_at
            """,
            (
                AGENT_SETTINGS_KEY,
                json.dumps(record, ensure_ascii=False, separators=(",", ":")),
                now,
            ),
        )

    @staticmethod
    def _to_public(record: dict[str, Any]) -> dict[str, Any]:
        token_hash = str(record.get("tokenHash") or "")
        return {
            "enabled": bool(record.get("enabled", True)),
            "allowHighRisk": bool(record.get("allowHighRisk", False)),
            "autoRollback": bool(record.get("autoRollback", True)),
            "tokenConfigured": bool(token_hash),
            "tokenPrefix": str(record.get("tokenPrefix") or "") if token_hash else "",
            "createdAt": record.get("createdAt") if token_hash else None,
            "lastUsedAt": record.get("lastUsedAt") if token_hash else None,
        }

    def get_public(self) -> dict[str, Any]:
        with self._database() as connection:
            return self._to_public(self._load_raw(connection))

    def update_policy(
        self,
        *,
        enabled: bool | None = None,
        allow_high_risk: bool | None = None,
        auto_rollback: bool | None = None,
    ) -> dict[str, Any]:
        with self._lock, self._database() as connection:
            record = self._load_raw(connection)
            if enabled is not None:
                record["enabled"] = bool(enabled)
            if allow_high_risk is not None:
                record["allowHighRisk"] = bool(allow_high_risk)
            if auto_rollback is not None:
                record["autoRollback"] = bool(auto_rollback)
            self._save_raw(connection, record)
            return self._to_public(record)

    def rotate_token(self) -> tuple[str, dict[str, Any]]:
        raw_token = AGENT_TOKEN_PREFIX + secrets.token_hex(24)
        digest = hashlib.sha256(raw_token.encode("utf-8")).hexdigest()
        now = int(time.time())
        with self._lock, self._database() as connection:
            record = self._load_raw(connection)
            record["tokenHash"] = digest
            record["tokenPrefix"] = raw_token[:12] + "••••"
            record["createdAt"] = now
            record["lastUsedAt"] = None
            self._save_raw(connection, record)
            return raw_token, self._to_public(record)

    def revoke_token(self) -> dict[str, Any]:
        with self._lock, self._database() as connection:
            record = self._load_raw(connection)
            record["tokenHash"] = ""
            record["tokenPrefix"] = ""
            record["createdAt"] = None
            record["lastUsedAt"] = None
            self._save_raw(connection, record)
            return self._to_public(record)

    def verify_bearer(self, raw_token: str) -> dict[str, Any]:
        cleaned = str(raw_token or "").strip()
        if not cleaned.startswith(AGENT_TOKEN_PREFIX):
            raise AgentAuthError(401, "invalid_agent_token", "AI Agent 令牌格式无效")
        digest = hashlib.sha256(cleaned.encode("utf-8")).hexdigest()

        now_mono = time.monotonic()
        should_touch = (now_mono - self._last_touch_ts) >= 60.0

        with self._database() as connection:
            record = self._load_raw(connection)
            stored_hash = str(record.get("tokenHash") or "")
            if not stored_hash or not hmac.compare_digest(stored_hash, digest):
                raise AgentAuthError(401, "invalid_agent_token", "AI Agent 令牌无效或已吊销")
            if not record.get("enabled", True):
                raise AgentAuthError(
                    403,
                    "agent_disabled",
                    "AI Agent 接入已在网关设置中关闭；请在「网关设置 -> AI Agent」中开启",
                )
            admin_row = connection.execute(
                "SELECT id, username FROM users WHERE role = 'admin' ORDER BY id LIMIT 1"
            ).fetchone()
            admin_id = int(admin_row["id"]) if admin_row else 1

            if should_touch:
                self._last_touch_ts = now_mono
                record["lastUsedAt"] = int(time.time())
                self._save_raw(connection, record)

        return {
            "id": admin_id,
            "username": "ai-agent",
            "role": "admin",
            "allowedDevices": [],
            "isAgent": True,
            "allowHighRisk": bool(record.get("allowHighRisk", False)),
            "autoRollback": bool(record.get("autoRollback", True)),
        }


def authorize_docker_agent_request(
    method: str,
    path: str,
    body_bytes: bytes,
    *,
    allow_high_risk: bool,
) -> None:
    """Enforce endpoint blocks, secret-leak prevention, and high-risk gates for Docker Agent tokens."""
    m = method.upper()
    p = path.rstrip("/") or "/"

    # Always forbidden for Agent tokens (prevent secret exfiltration and self-escalation).
    if p == "/api/agent/policy" and m == "GET":
        return

    forbidden_prefixes = (
        "/api/agent/access",
        "/api/auth",
        "/api/users",
        "/api/gateway/proxy/credentials",
        "/api/ai/settings",
        "/api/github-sync",
        "/sub/",
    )
    if any(p == prefix.rstrip("/") or p.startswith(prefix) for prefix in forbidden_prefixes) or p.endswith("/rotate-token"):
        raise AgentAuthError(
            403,
            "agent_forbidden",
            "该凭证或权限管理接口不允许由 AI Agent 访问，请在 Web 管理面板手动操作",
        )

    if allow_high_risk:
        return

    # High-risk gates when allow_high_risk is False.
    def deny(action: str) -> None:
        raise AgentAuthError(
            403,
            "agent_high_risk_blocked",
            f"AI Agent 当前未获准执行高危操作（{action}）；如确需授权，请在「网关设置 -> AI Agent」中开启「允许高危变更」",
        )

    if m == "DELETE" and p.startswith("/api/subscriptions/"):
        deny("删除订阅来源")
    if m == "PATCH" and p.startswith("/api/subscriptions/"):
        payload = _try_json_dict(body_bytes)
        if payload.get("url"):
            deny("覆盖已有订阅源地址")
    if m == "DELETE" and p.startswith("/api/combos/"):
        deny("删除组合订阅")
    if m == "POST" and p == "/api/rules/reset":
        deny("重置全部规则工作区")
    if m == "POST" and p == "/api/rules/rule-sets":
        deny("新增外部远程规则集 URL")
    if m == "DELETE" and p.startswith("/api/rules/rule-sets/"):
        deny("删除规则集")
    if m == "PATCH" and p.startswith("/api/rules/rule-sets/"):
        payload = _try_json_dict(body_bytes)
        if payload.get("url"):
            deny("修改远程规则集下载 URL")
    if m == "DELETE" and p == "/api/geoip/mmdb":
        deny("删除离线 GeoIP 数据库")
    if (m == "PUT" and p == "/api/g94") or (m == "POST" and p == "/api/g94/bootstrap"):
        deny("修改 G94 专线隧道密钥与配置")


def redact_agent_subscriptions_payload(payload: dict[str, Any]) -> dict[str, Any]:
    """Strip secret delivery tokens/paths from /api/subscriptions responses for AI Agents."""
    for item in payload.get("subscriptions") or []:
        if isinstance(item, dict):
            item.pop("deliveryPaths", None)
            item.pop("deliveryToken", None)
    pool = payload.get("gatewayPool")
    if isinstance(pool, dict):
        pool.pop("deliveryPaths", None)
        pool.pop("deliveryToken", None)
    return payload


def redact_agent_combos_payload(items: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Strip secret delivery tokens/paths from /api/combos responses for AI Agents."""
    for item in items:
        if isinstance(item, dict):
            item.pop("deliveryPaths", None)
            item.pop("deliveryToken", None)
    return items


def _try_json_dict(body_bytes: bytes) -> dict[str, Any]:
    if not body_bytes:
        return {}
    try:
        parsed = json.loads(body_bytes.decode("utf-8"))
        return parsed if isinstance(parsed, dict) else {}
    except (UnicodeDecodeError, json.JSONDecodeError):
        return {}
