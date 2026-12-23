from __future__ import annotations

import asyncio
from dataclasses import replace
import json
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import httpx
from fastapi import HTTPException

from server.database import connect, migrate
from server.health import (
    HealthMonitor,
    aggregate_gateway_health,
    evaluate_combo_health,
    evaluate_subscription_health,
    resolve_entry_chain,
)
from server import main as server_main


class FakeMihomo:
    def __init__(self, proxies: dict, delays: dict[str, int | Exception | None]):
        self.proxies = proxies
        self.delays = delays
        self.delay_calls: list[tuple[str, str]] = []

    async def get(self, path: str) -> dict:
        if path == "/proxies":
            return {"proxies": self.proxies}
        raise httpx.HTTPError(f"unexpected path {path}")

    async def test_delay(self, name: str, url: str = "", timeout_ms: int = 4000) -> int | None:
        self.delay_calls.append((name, url))
        result = self.delays.get(name)
        if isinstance(result, Exception):
            raise result
        return result


class PureHealthEvaluationTests(unittest.TestCase):
    def test_evaluate_subscription_health_all_states(self):
        now = 1_800_000_000

        # 1. Pending (never fetched, no error)
        pending = evaluate_subscription_health(
            {"nodeCount": 0, "fetchedAt": None, "lastError": None, "usage": {}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(pending["level"], "pending")
        self.assertEqual(pending["label"], "待拉取")

        # 2. Standby healthy
        standby = evaluate_subscription_health(
            {"nodeCount": 56, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(standby["level"], "healthy")
        self.assertEqual(standby["label"], "备用就绪")
        self.assertEqual(standby["reason"], "56 节点 · 备用")

        # 3. Active healthy with live probe
        active_ok = evaluate_subscription_health(
            {"nodeCount": 7, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            {"aliveNodes": 7, "testedNodes": 7, "totalNodes": 7, "medianDelayMs": 175, "bestDelayMs": 92, "checkedAt": now - 5},
            active_in_gateway=True,
            now=now,
        )
        self.assertEqual(active_ok["level"], "healthy")
        self.assertEqual(active_ok["label"], "健康")
        self.assertEqual(active_ok["availability"], 1.0)
        self.assertEqual(active_ok["reason"], "7/7 可用 · 175 ms")

        # 4. Active degraded (<70% availability)
        partial = evaluate_subscription_health(
            {"nodeCount": 10, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            {"aliveNodes": 5, "testedNodes": 10, "totalNodes": 10, "medianDelayMs": 220, "bestDelayMs": 150, "checkedAt": now - 5},
            active_in_gateway=True,
            now=now,
        )
        self.assertEqual(partial["level"], "degraded")
        self.assertEqual(partial["label"], "部分可用")
        self.assertEqual(partial["availability"], 0.5)

        # 5. Active degraded (high median latency >= 1000ms)
        high_lat = evaluate_subscription_health(
            {"nodeCount": 4, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            {"aliveNodes": 4, "testedNodes": 4, "totalNodes": 4, "medianDelayMs": 1280, "bestDelayMs": 950, "checkedAt": now - 5},
            active_in_gateway=True,
            now=now,
        )
        self.assertEqual(high_lat["level"], "degraded")
        self.assertEqual(high_lat["label"], "延迟偏高")

        # 6. Active all dead (0/N) -> error
        all_dead = evaluate_subscription_health(
            {"nodeCount": 7, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            {"aliveNodes": 0, "testedNodes": 7, "totalNodes": 7, "medianDelayMs": None, "bestDelayMs": None, "checkedAt": now - 5},
            active_in_gateway=True,
            now=now,
        )
        self.assertEqual(all_dead["level"], "error")
        self.assertEqual(all_dead["label"], "节点全失")
        self.assertEqual(all_dead["reason"], "0/7 可用")

        # 7. Expiring within 7 days -> degraded
        expiring = evaluate_subscription_health(
            {"nodeCount": 12, "fetchedAt": now - 60, "lastError": None, "usage": {"expire": now + 3 * 86400}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(expiring["level"], "degraded")
        self.assertEqual(expiring["label"], "即将到期")

        # 8. Expired -> error
        expired = evaluate_subscription_health(
            {"nodeCount": 12, "fetchedAt": now - 60, "lastError": None, "usage": {"expire": now - 10}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(expired["level"], "error")
        self.assertEqual(expired["label"], "已过期")

        # 9. Quota >= 85% -> degraded; >= 98% -> error
        quota_warn = evaluate_subscription_health(
            {"nodeCount": 12, "fetchedAt": now - 60, "lastError": None, "usage": {"upload": 10, "download": 80, "total": 100}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(quota_warn["level"], "degraded")
        self.assertEqual(quota_warn["label"], "流量紧张")

        quota_full = evaluate_subscription_health(
            {"nodeCount": 12, "fetchedAt": now - 60, "lastError": None, "usage": {"upload": 10, "download": 89, "total": 100}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(quota_full["level"], "error")
        self.assertEqual(quota_full["label"], "流量耗尽")

        # 10. Fetch error -> error
        fetch_err = evaluate_subscription_health(
            {"nodeCount": 12, "fetchedAt": now - 60, "lastError": "HTTP 502", "usage": {}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(fetch_err["level"], "error")
        self.assertEqual(fetch_err["label"], "刷新失败")

        # 11. Fetched but 0 nodes -> error
        empty_nodes = evaluate_subscription_health(
            {"nodeCount": 0, "fetchedAt": now - 60, "lastError": None, "usage": {}},
            None,
            active_in_gateway=False,
            now=now,
        )
        self.assertEqual(empty_nodes["level"], "error")
        self.assertEqual(empty_nodes["label"], "无可用节点")

    def test_evaluate_combo_health(self):
        combo = {"subscriptionIds": ["s1", "s2"], "pool": {"nodeCount": 6}, "lastError": None}
        probes = {
            "s1": {"aliveNodes": 3, "testedNodes": 3, "delays": [120, 150, 180], "checkedAt": 1000},
            "s2": {"aliveNodes": 2, "testedNodes": 3, "delays": [200, 260], "checkedAt": 1010},
        }
        active = evaluate_combo_health(combo, probes, active_in_gateway=True)
        self.assertEqual(active["level"], "healthy")
        self.assertEqual(active["aliveNodes"], 5)
        self.assertEqual(active["testedNodes"], 6)
        self.assertEqual(active["medianDelayMs"], 180)
        self.assertEqual(active["bestDelayMs"], 120)

        degraded_probes = {
            "s1": {"aliveNodes": 1, "testedNodes": 3, "delays": [140], "checkedAt": 1000},
            "s2": {"aliveNodes": 1, "testedNodes": 3, "delays": [200], "checkedAt": 1010},
        }
        degraded = evaluate_combo_health(combo, degraded_probes, active_in_gateway=True)
        self.assertEqual(degraded["level"], "degraded")
        self.assertEqual(degraded["label"], "部分可用")

        dead_probes = {
            "s1": {"aliveNodes": 0, "testedNodes": 3, "delays": [], "checkedAt": 1000},
            "s2": {"aliveNodes": 0, "testedNodes": 3, "delays": [], "checkedAt": 1010},
        }
        dead = evaluate_combo_health(combo, dead_probes, active_in_gateway=True)
        self.assertEqual(dead["level"], "error")
        self.assertEqual(dead["label"], "节点全失")

        standby = evaluate_combo_health(combo, probes, active_in_gateway=False)
        self.assertEqual(standby["level"], "healthy")
        self.assertEqual(standby["label"], "备用就绪")

    def test_resolve_entry_chain_and_cycle_protection(self):
        proxies = {
            "🚀 节点选择": {"type": "Selector", "all": ["🇺🇸 美国", "DIRECT"], "now": "🇺🇸 美国"},
            "🇺🇸 美国": {"type": "Selector", "all": ["🇺🇸 美国最佳"], "now": "🇺🇸 美国最佳"},
            "🇺🇸 美国最佳": {"type": "URLTest", "all": ["US-01"], "now": "US-01"},
            "US-01": {"type": "Shadowsocks", "alive": True},
        }
        entry, exit_node, chain = resolve_entry_chain(proxies)
        self.assertEqual(entry, "🚀 节点选择")
        self.assertEqual(exit_node, "US-01")
        self.assertEqual(chain, ["🚀 节点选择", "🇺🇸 美国", "🇺🇸 美国最佳", "US-01"])

        cyclic = {
            "节点选择": {"type": "Selector", "all": ["A"], "now": "A"},
            "A": {"type": "Selector", "all": ["节点选择"], "now": "节点选择"},
        }
        entry2, exit2, chain2 = resolve_entry_chain(cyclic)
        self.assertEqual(entry2, "节点选择")
        self.assertEqual(exit2, "A")
        self.assertEqual(chain2, ["节点选择", "A"])

    def test_aggregate_gateway_health_verdicts(self):
        base_direct = {"ok": True, "delayMs": 14, "error": None}
        base_proxy = {"ok": True, "delayMs": 210, "entryGroup": "🚀 节点选择", "exitNode": "US-01", "chain": ["🚀 节点选择", "US-01"], "error": None}

        ok = aggregate_gateway_health(
            core_ok=True, core_version="v1.19.29", direct=base_direct, proxy=base_proxy,
            db_ok=True, active_source=None, checked_at=100, probing=False,
        )
        self.assertEqual(ok["level"], "healthy")
        self.assertEqual(ok["label"], "网关正常")

        proxy_down = aggregate_gateway_health(
            core_ok=True, core_version="v1.19.29", direct=base_direct,
            proxy={**base_proxy, "ok": False, "delayMs": None, "error": "timeout"},
            db_ok=True, active_source=None, checked_at=100, probing=False,
        )
        self.assertEqual(proxy_down["level"], "degraded")
        self.assertEqual(proxy_down["label"], "出口异常")

        both_down = aggregate_gateway_health(
            core_ok=True, core_version="v1.19.29",
            direct={"ok": False, "delayMs": None, "error": "timeout"},
            proxy={**base_proxy, "ok": False, "delayMs": None, "error": "timeout"},
            db_ok=True, active_source=None, checked_at=100, probing=False,
        )
        self.assertEqual(both_down["level"], "offline")
        self.assertEqual(both_down["label"], "网络中断")

        core_down = aggregate_gateway_health(
            core_ok=False, core_version="", direct=base_direct, proxy=base_proxy,
            db_ok=True, active_source=None, checked_at=100, probing=False,
        )
        self.assertEqual(core_down["level"], "offline")
        self.assertEqual(core_down["label"], "网关离线")

        slow_proxy = aggregate_gateway_health(
            core_ok=True, core_version="v1.19.29", direct=base_direct,
            proxy={**base_proxy, "delayMs": 1450},
            db_ok=True, active_source=None, checked_at=100, probing=False,
        )
        self.assertEqual(slow_proxy["level"], "degraded")
        self.assertEqual(slow_proxy["label"], "延迟偏高")

        zero_nodes = aggregate_gateway_health(
            core_ok=True, core_version="v1.19.29", direct=base_direct, proxy=base_proxy,
            db_ok=True,
            active_source={"name": "G94Cloud", "kind": "subscription", "aliveNodes": 0, "testedNodes": 7, "totalNodes": 7, "medianDelayMs": None},
            checked_at=100, probing=False,
        )
        self.assertEqual(zero_nodes["level"], "degraded")
        self.assertEqual(zero_nodes["label"], "节点异常")


class HealthMonitorAsyncTests(unittest.TestCase):
    def test_single_subscription_raw_names_and_combo_canonical_names(self):
        async def run():
            # Single subscription mode: raw Mihomo leaf names (no provider prefix)
            proxies_single = {
                "🚀 节点选择": {"type": "Selector", "all": ["🇨🇳 中国台湾 省际专线", "🇭🇰 中国香港 特区专线"], "now": "🇨🇳 中国台湾 省际专线"},
                "🇨🇳 中国台湾 省际专线": {"type": "Socks5", "alive": True},
                "🇭🇰 中国香港 特区专线": {"type": "Socks5", "alive": True},
            }
            fake = FakeMihomo(
                proxies=proxies_single,
                delays={
                    "DIRECT": 14,
                    "🚀 节点选择": 240,
                    "🇨🇳 中国台湾 省际专线": 180,
                    "🇭🇰 中国香港 特区专线": httpx.ReadTimeout("timeout"),
                },
            )
            collector_stub = SimpleNamespace(online=True, version="v1.19.34")
            mapping_state = [
                ("G94Cloud", "subscription", {"sub-g94": ["🇨🇳 中国台湾 省际专线", "🇭🇰 中国香港 特区专线"]})
            ]
            monitor = HealthMonitor(
                mihomo=fake,
                collector=collector_stub,
                db_check_fn=lambda: True,
                active_mapping_fn=lambda: mapping_state[0],
                cooldown_seconds=5,
            )

            gw = await monitor.probe_gateway(force=True)
            self.assertEqual(gw["level"], "healthy")
            self.assertEqual(gw["checks"]["direct"]["delayMs"], 14)
            self.assertEqual(gw["checks"]["proxy"]["delayMs"], 240)
            self.assertEqual(gw["checks"]["proxy"]["exitNode"], "🇨🇳 中国台湾 省际专线")

            sub_results = await monitor.probe_active_subscriptions()
            self.assertIn("sub-g94", sub_results)
            self.assertEqual(sub_results["sub-g94"]["testedNodes"], 2)
            self.assertEqual(sub_results["sub-g94"]["aliveNodes"], 1)
            self.assertEqual(sub_results["sub-g94"]["medianDelayMs"], 180)

            # Switch to combo mode: canonical names, old sub-g94 probe should be pruned
            fake.proxies = {
                "🚀 节点选择": {"type": "Selector", "all": ["🇺🇸 奶昔-US 01", "🇭🇰 Amy-HK 01"], "now": "🇺🇸 奶昔-US 01"},
                "🇺🇸 奶昔-US 01": {"type": "Shadowsocks", "alive": True},
                "🇭🇰 Amy-HK 01": {"type": "Shadowsocks", "alive": True},
            }
            fake.delays.update({"🇺🇸 奶昔-US 01": 160, "🇭🇰 Amy-HK 01": 90})
            mapping_state[0] = (
                "组合·主力",
                "combo",
                {"sub-a": ["🇺🇸 奶昔-US 01"], "sub-b": ["🇭🇰 Amy-HK 01"]},
            )
            combo_results = await monitor.probe_active_subscriptions()
            self.assertNotIn("sub-g94", monitor.all_subscription_probes())
            self.assertEqual(combo_results["sub-a"]["aliveNodes"], 1)
            self.assertEqual(combo_results["sub-b"]["bestDelayMs"], 90)

            # Collector drop should immediately reflect offline in gateway_snapshot()
            collector_stub.online = False
            snap = monitor.gateway_snapshot()
            self.assertEqual(snap["level"], "offline")
            self.assertFalse(snap["checks"]["core"]["ok"])

        asyncio.run(run())


class HealthEndpointTests(unittest.TestCase):
    def test_health_routes_and_viewer_isolation(self):
        async def run():
            with tempfile.TemporaryDirectory() as directory:
                db_path = Path(directory) / "egresscope.db"
                with connect(db_path) as connection:
                    migrate(connection)
                    now = int(time.time())
                    connection.execute(
                        "INSERT INTO users(id, username, password_hash, role, created_at) VALUES(1, 'admin', 'x', 'admin', ?)",
                        (now,),
                    )
                    connection.execute(
                        "INSERT INTO users(id, username, password_hash, role, created_at) VALUES(2, 'alice', 'x', 'viewer', ?)",
                        (now,),
                    )
                    connection.execute(
                        "INSERT INTO users(id, username, password_hash, role, created_at) VALUES(3, 'bob', 'x', 'viewer', ?)",
                        (now,),
                    )
                    nodes_json = json.dumps([{"name": "🇭🇰 HK-01", "type": "ss", "server": "hk.example.com", "port": 443}])
                    connection.execute(
                        """
                        INSERT INTO subscriptions(
                            id, owner_id, name, url, interval_seconds, enabled, gateway_enabled,
                            url_repeatable, delivery_token, source_format, node_count,
                            payload_json, raw_payload_json, usage_json, fetched_at, created_at, updated_at
                        ) VALUES(?, ?, ?, ?, 21600, 1, ?, 1, ?, 'mihomo', 1, ?, ?, '{}', ?, ?, ?)
                        """,
                        ("sub-admin", 1, "G94Cloud", "https://example.com/sub1", 1, "tok1", nodes_json, nodes_json, now - 60, now, now),
                    )
                    connection.execute(
                        """
                        INSERT INTO subscriptions(
                            id, owner_id, name, url, interval_seconds, enabled, gateway_enabled,
                            url_repeatable, delivery_token, source_format, node_count,
                            payload_json, raw_payload_json, usage_json, fetched_at, created_at, updated_at
                        ) VALUES(?, ?, ?, ?, 21600, 1, ?, 1, ?, 'mihomo', 1, ?, ?, '{}', ?, ?, ?)
                        """,
                        ("sub-bob", 3, "BobSub", "https://example.com/sub2", 0, "tok2", nodes_json, nodes_json, now - 60, now, now),
                    )
                    connection.execute(
                        """
                        INSERT INTO rotation_combos(
                            id, owner_id, name, subscription_ids, strategy,
                            rotate_interval_seconds, cross_region_interval_seconds,
                            enabled, gateway_enabled, delivery_token, state_json, created_at, updated_at
                        ) VALUES('combo-1', 1, '主力组合', '["sub-admin"]', 'smart', 1800, 259200, 1, 0, 'ctok1', '{}', ?, ?)
                        """,
                        (now, now),
                    )

                fake_mihomo = FakeMihomo(
                    proxies={
                        "🚀 节点选择": {"type": "Selector", "all": ["🇭🇰 HK-01"], "now": "🇭🇰 HK-01"},
                        "🇭🇰 HK-01": {"type": "Shadowsocks", "alive": True},
                    },
                    delays={"DIRECT": 12, "🚀 节点选择": 195, "🇭🇰 HK-01": 195},
                )
                collector_stub = SimpleNamespace(online=True, version="v1.19.34")
                admin = {"id": 1, "username": "admin", "role": "admin"}
                alice = {"id": 2, "username": "alice", "role": "viewer"}
                bob = {"id": 3, "username": "bob", "role": "viewer"}

                with patch.object(server_main, "settings", replace(server_main.settings, data_dir=Path(directory))):
                    monitor = HealthMonitor(
                        mihomo=fake_mihomo,
                        collector=collector_stub,
                        db_check_fn=server_main._check_db_health,
                        active_mapping_fn=server_main._active_subscription_node_map,
                        cooldown_seconds=0,
                    )
                    with patch.object(server_main, "health_monitor", monitor):
                        gw_check = await server_main.check_gateway_health(admin)
                        self.assertEqual(gw_check["health"]["level"], "healthy")
                        self.assertEqual(gw_check["health"]["checks"]["direct"]["delayMs"], 12)
                        self.assertEqual(gw_check["health"]["checks"]["proxy"]["delayMs"], 195)

                        gw_get = await server_main.gateway_health(alice)
                        self.assertEqual(gw_get["health"]["level"], "healthy")

                        # Active subscription health check probes real node
                        sub_res = await server_main.check_subscription_health("sub-admin", admin)
                        self.assertEqual(sub_res["health"]["level"], "healthy")
                        self.assertEqual(sub_res["health"]["aliveNodes"], 1)
                        self.assertEqual(sub_res["health"]["medianDelayMs"], 195)

                        # Subscription list includes health and summary counts
                        listing = await server_main.subscription_list(admin)
                        self.assertIn("healthyCount", listing["summary"])
                        by_id = {row["id"]: row for row in listing["subscriptions"]}
                        self.assertEqual(by_id["sub-admin"]["health"]["reason"], "1/1 可用 · 195 ms")
                        self.assertEqual(by_id["sub-bob"]["health"]["label"], "备用就绪")

                        # Viewer isolation: alice cannot check bob's subscription
                        with self.assertRaises(HTTPException) as ctx:
                            await server_main.check_subscription_health("sub-bob", alice)
                        self.assertEqual(ctx.exception.status_code, 404)

                        # Bob can check his own standby subscription cleanly
                        bob_res = await server_main.check_subscription_health("sub-bob", bob)
                        self.assertEqual(bob_res["health"]["label"], "备用就绪")

        asyncio.run(run())


if __name__ == "__main__":
    unittest.main()
