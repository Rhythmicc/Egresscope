from __future__ import annotations

import json
import re
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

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


def read_package_version(default: str = "0.4.1") -> str:
    """Read the panel package version from package.json when available."""
    pkg = Path(__file__).resolve().parent.parent / "package.json"
    try:
        payload = json.loads(pkg.read_text(encoding="utf-8"))
        version = str(payload.get("version") or "").strip()
        if version:
            return version
    except (OSError, json.JSONDecodeError):
        pass
    return default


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


def _traffic_summary(rows: list[Any]) -> dict[str, int]:
    up = sum(int(row["up"] or 0) for row in rows)
    down = sum(int(row["down"] or 0) for row in rows)
    return {"up": up, "down": down, "traffic": up + down}
