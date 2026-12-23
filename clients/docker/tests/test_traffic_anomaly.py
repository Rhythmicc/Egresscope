import asyncio
from dataclasses import replace
import tempfile
import unittest
from pathlib import Path
from unittest.mock import AsyncMock, patch

from fastapi import HTTPException

from server.database import connect, migrate
from server.schemas import TrafficAnomalyResolveRequest
from server.traffic_anomaly import (
    DEFAULT_WINDOW_SECONDS,
    TargetTrafficWindow,
    TrafficAnomalyStore,
    fallback_autonomous_decision,
    is_protected_target,
    target_rule,
)
from server import main as server_main


class TargetTrafficWindowTests(unittest.TestCase):
    def test_aggregates_same_device_and_target_across_connections(self):
        window = TargetTrafficWindow()
        now = 10_000
        window.record(now - 20, "192.168.31.42", "cdn.example.com", 10, 20)
        window.record(now - 5, "192.168.31.42", "cdn.example.com", 30, 40)
        window.record(now - 5, "192.168.31.225", "cdn.example.com", 100, 200)
        self.assertEqual(
            window.usage("192.168.31.42", "CDN.EXAMPLE.COM.", now),
            {"upload": 40, "download": 60, "traffic": 100},
        )

    def test_prunes_samples_outside_five_minute_window(self):
        window = TargetTrafficWindow()
        now = 10_000
        window.record(now - DEFAULT_WINDOW_SECONDS - 1, "192.168.31.42", "cdn.example.com", 100, 200)
        window.record(now, "192.168.31.42", "cdn.example.com", 1, 2)
        self.assertEqual(window.usage("192.168.31.42", "cdn.example.com", now)["traffic"], 3)

    def test_global_prune_discards_inactive_target_state(self):
        window = TargetTrafficWindow()
        now = 10_000
        window.record(now - DEFAULT_WINDOW_SECONDS - 1, "192.168.31.42", "old.example.com", 100, 200)
        window.prune(now)
        self.assertEqual(window.usage("192.168.31.42", "old.example.com", now)["traffic"], 0)


class TrafficAnomalyRuleTests(unittest.TestCase):
    def test_rule_builder_only_emits_constrained_domain_or_host_rules(self):
        connection = {"host": "cdn.example.com", "destinationIP": "203.0.113.8"}
        self.assertEqual(target_rule(connection, "block"), "DOMAIN,cdn.example.com,REJECT")
        self.assertEqual(target_rule(connection, "direct"), "DOMAIN,cdn.example.com,DIRECT")
        self.assertEqual(
            target_rule({"host": "", "destinationIP": "8.8.8.8"}, "direct"),
            "IP-CIDR,8.8.8.8/32,DIRECT,no-resolve",
        )
        with self.assertRaises(ValueError):
            target_rule(connection, "arbitrary")

    def test_private_and_configured_targets_are_always_protected(self):
        self.assertTrue(is_protected_target("", "192.168.31.1", []))
        self.assertTrue(is_protected_target("api.example.internal", "8.8.8.8", ["example.internal"]))
        self.assertFalse(is_protected_target("cdn.example.com", "8.8.8.8", ["example.internal"]))

    def test_fallback_autonomous_decision_distinguishes_download_vs_exfiltration(self):
        # Academic / CDN domain download -> direct
        decision, _ = fallback_autonomous_decision(
            {"host": "www.dmsa.unipd.it", "destinationIP": "147.162.78.6", "windowUpload": 1000, "windowDownload": 5_400_000_000}
        )
        self.assertEqual(decision, "direct")

        # Bare IP heavy upload -> block
        decision2, _ = fallback_autonomous_decision(
            {"host": "", "destinationIP": "103.196.86.103", "windowUpload": 5_400_000_000, "windowDownload": 10_000}
        )
        self.assertEqual(decision2, "block")

        # Domain heavy upload -> block
        decision3, _ = fallback_autonomous_decision(
            {"host": "upload.unknown.example", "destinationIP": "203.0.113.5", "windowUpload": 4_500_000_000, "windowDownload": 500_000_000}
        )
        self.assertEqual(decision3, "block")


class TrafficAnomalyStoreTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.path = Path(self.temporary.name) / "egresscope.db"
        with connect(self.path) as connection:
            migrate(connection)

        def database():
            return connect(self.path)

        self.store = TrafficAnomalyStore(database)

    def tearDown(self):
        self.temporary.cleanup()

    def test_defaults_are_safe_and_settings_persist(self):
        initial = self.store.get_settings()
        self.assertTrue(initial["enabled"])
        self.assertFalse(initial["autonomous"])
        updated = self.store.update_settings(
            {
                "autonomous": True,
                "thresholdBytes": 2 * 1024**3,
                "actionPolicy": "ai",
                "cooldownSeconds": 1800,
                "protectedTargets": ["router.local", "example.internal"],
            }
        )
        self.assertTrue(updated["autonomous"])
        self.assertEqual(updated["thresholdBytes"], 2 * 1024**3)

    def test_reservation_deduplicates_same_device_target_window(self):
        connection = {
            "id": "connection-1",
            "device": "U55C",
            "sourceIP": "192.168.31.42",
            "host": "cdn.example.com",
            "destinationIP": "8.8.8.8",
            "upload": 10,
            "download": 20,
            "windowTraffic": 30,
            "route": "proxy",
            "rule": "最终兜底",
            "policy": "美国最佳",
            "node": "美国 01",
        }
        first = self.store.reserve(connection, 100)
        second = self.store.reserve({**connection, "id": "connection-2", "anomalyKey": "next-event"}, 100)
        self.assertIsInstance(first, int)
        self.assertIsNone(second)
        actions = self.store.list_actions(allowed_devices=None)
        self.assertEqual(actions["count"], 1)
        self.assertEqual(actions["actions"][0]["status"], "analyzing")
        self.assertEqual(actions["actions"][0]["traffic"], 30)


class TrafficAnomalyMitigationTests(unittest.TestCase):
    def test_autonomous_ai_alert_falls_back_and_executes_rule(self):
        async def run():
            with tempfile.TemporaryDirectory() as directory:
                db_path = Path(directory) / "egresscope.db"
                with connect(db_path) as connection:
                    migrate(connection)

                with patch.object(server_main, "settings", replace(server_main.settings, data_dir=Path(directory))):
                    conn = {
                        "id": "conn-1",
                        "device": "127.0.0.1",
                        "sourceIP": "127.0.0.1",
                        "host": "www.dmsa.unipd.it",
                        "destinationIP": "147.162.78.6",
                        "windowTraffic": 5_400_000_000,
                        "windowUpload": 1024,
                        "windowDownload": 5_399_998_976,
                        "windowSeconds": 300,
                        "route": "proxy",
                        "rule": "最终兜底",
                        "policy": "🇺🇸 美国最佳",
                        "node": "🇺🇸 美国洛杉矶 06",
                        "affectedConnectionIds": ["conn-1"],
                    }
                    action_id = server_main.traffic_anomalies.reserve(conn, 5 * 1024**3)
                    self.assertIsNotNone(action_id)

                    added_rules: list[str] = []
                    with (
                        patch.object(
                            server_main.traffic_anomaly_ai,
                            "decide",
                            new=AsyncMock(return_value={"decision": "alert", "reason": "证据不足"}),
                        ),
                        patch.object(server_main.rule_workspace, "summary", return_value={"customRules": []}),
                        patch.object(
                            server_main.rule_workspace,
                            "add_custom_rule",
                            side_effect=lambda content, placement, note: added_rules.append(content),
                        ),
                        patch.object(server_main.rule_workspace, "apply", new=AsyncMock()),
                        patch.object(server_main.mihomo, "close_connections", new=AsyncMock(return_value=(1, 0))),
                    ):
                        await server_main._handle_traffic_anomaly(
                            action_id,
                            conn,
                            {"autonomous": True, "actionPolicy": "ai", "cooldownSeconds": 3600},
                        )

                    action = server_main.traffic_anomalies.get_action(action_id)
                    self.assertEqual(action["status"], "executed")
                    self.assertEqual(action["decision"], "direct")
                    self.assertEqual(action["ruleContent"], "DOMAIN,www.dmsa.unipd.it,DIRECT")
                    self.assertEqual(added_rules, ["DOMAIN,www.dmsa.unipd.it,DIRECT"])

                    # When autonomous=False, stays alerted without writing rules
                    conn2 = {**conn, "host": "other.example.edu", "anomalyKey": "k2"}
                    action_id_2 = server_main.traffic_anomalies.reserve(conn2, 5 * 1024**3)
                    with patch.object(
                        server_main.traffic_anomaly_ai,
                        "decide",
                        new=AsyncMock(return_value={"decision": "alert", "reason": "仅提醒"}),
                    ):
                        await server_main._handle_traffic_anomaly(
                            action_id_2,
                            conn2,
                            {"autonomous": False, "actionPolicy": "ai", "cooldownSeconds": 3600},
                        )
                    action2 = server_main.traffic_anomalies.get_action(action_id_2)
                    self.assertEqual(action2["status"], "alerted")
                    self.assertEqual(action2["ruleContent"], "")

        asyncio.run(run())

    def test_manual_resolve_endpoint_handles_direct_block_dismiss_and_protection(self):
        async def run():
            with tempfile.TemporaryDirectory() as directory:
                db_path = Path(directory) / "egresscope.db"
                with connect(db_path) as connection:
                    migrate(connection)
                    connection.execute(
                        "INSERT INTO users(id, username, password_hash, role, created_at) VALUES(1, 'admin', 'x', 'admin', 1)"
                    )
                admin = {"id": 1, "username": "admin", "role": "admin"}

                with patch.object(server_main, "settings", replace(server_main.settings, data_dir=Path(directory))):
                    conn = {
                        "id": "conn-a",
                        "device": "127.0.0.1",
                        "sourceIP": "127.0.0.1",
                        "host": "www.dmsa.unipd.it",
                        "destinationIP": "147.162.78.6",
                        "windowTraffic": 5_400_000_000,
                        "route": "proxy",
                        "rule": "最终兜底",
                        "policy": "🇺🇸 美国最佳",
                        "node": "🇺🇸 美国洛杉矶 06",
                    }
                    aid1 = server_main.traffic_anomalies.reserve(conn, 5 * 1024**3)
                    server_main.traffic_anomalies.complete(aid1, decision="alert", reason="证据不足", status="alerted")

                    aid2 = server_main.traffic_anomalies.reserve({**conn, "host": "", "destinationIP": "103.196.86.103", "anomalyKey": "k-ip"}, 5 * 1024**3)
                    server_main.traffic_anomalies.complete(aid2, decision="alert", reason="疑似外传", status="alerted")

                    aid3 = server_main.traffic_anomalies.reserve({**conn, "host": "ignore.example.org", "anomalyKey": "k-ign"}, 5 * 1024**3)
                    server_main.traffic_anomalies.complete(aid3, decision="alert", reason="测试", status="alerted")

                    aid_prot = server_main.traffic_anomalies.reserve({**conn, "host": "router.local", "destinationIP": "192.168.1.1", "anomalyKey": "k-prot"}, 5 * 1024**3)
                    server_main.traffic_anomalies.complete(aid_prot, decision="alert", reason="内网", status="alerted")

                    with (
                        patch.object(server_main.rule_workspace, "summary", return_value={"customRules": []}),
                        patch.object(server_main.rule_workspace, "add_custom_rule") as add_rule,
                        patch.object(server_main.rule_workspace, "apply", new=AsyncMock()),
                        patch.object(server_main.mihomo, "close_connections", new=AsyncMock(return_value=(0, 0))),
                    ):
                        res1 = await server_main.resolve_traffic_anomaly(aid1, TrafficAnomalyResolveRequest(decision="direct"), admin)
                        self.assertEqual(res1["action"]["status"], "executed")
                        self.assertEqual(res1["action"]["ruleContent"], "DOMAIN,www.dmsa.unipd.it,DIRECT")

                        res2 = await server_main.resolve_traffic_anomaly(aid2, TrafficAnomalyResolveRequest(decision="block"), admin)
                        self.assertEqual(res2["action"]["status"], "executed")
                        self.assertEqual(res2["action"]["ruleContent"], "IP-CIDR,103.196.86.103/32,REJECT,no-resolve")
                        self.assertEqual(add_rule.call_count, 2)

                        res3 = await server_main.resolve_traffic_anomaly(aid3, TrafficAnomalyResolveRequest(decision="dismiss"), admin)
                        self.assertEqual(res3["action"]["status"], "skipped")

                        with self.assertRaises(HTTPException) as ctx_prot:
                            await server_main.resolve_traffic_anomaly(aid_prot, TrafficAnomalyResolveRequest(decision="block"), admin)
                        self.assertEqual(ctx_prot.exception.status_code, 422)

                        with self.assertRaises(HTTPException) as ctx_404:
                            await server_main.resolve_traffic_anomaly(999999, TrafficAnomalyResolveRequest(decision="dismiss"), admin)
                        self.assertEqual(ctx_404.exception.status_code, 404)

        asyncio.run(run())


if __name__ == "__main__":
    unittest.main()
