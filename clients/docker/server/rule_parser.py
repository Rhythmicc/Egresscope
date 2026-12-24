from __future__ import annotations

import re
from typing import Any

RULE_OPTIONS = {"no-resolve"}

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


def _canonical_rule_type(value: str) -> str:
    raw = re.sub(r"[^A-Za-z0-9]", "", value or "").upper()
    return RULE_TYPE_ALIASES.get(raw, (value or "UNKNOWN").upper())
