import unittest
from unittest.mock import AsyncMock, MagicMock, patch

import httpx

from server import main
from server.mihomo import MihomoClient
from server.schemas import SmartResetRequest


class SmartIntegrationTests(unittest.IsolatedAsyncioTestCase):
    async def test_reload_config_prefers_smart_sidecar_with_fallback(self):
        client = MihomoClient("http://127.0.0.1:9090", "secret", "http://127.0.0.1:9091")
        client.client = AsyncMock()
        client.smart_client = AsyncMock()

        ok_resp = MagicMock()
        ok_resp.status_code = 200
        ok_resp.raise_for_status = MagicMock()
        client.smart_client.put = AsyncMock(return_value=ok_resp)

        await client.reload_config("mode: rule\n")
        client.smart_client.put.assert_awaited_once_with("/reload", json={"payload": "mode: rule\n"})
        client.client.put.assert_not_awaited()

        # Fallback to /configs?force=true when sidecar is unreachable.
        client.smart_client.put = AsyncMock(side_effect=httpx.ConnectError("refused"))
        fallback_resp = MagicMock()
        fallback_resp.status_code = 204
        fallback_resp.raise_for_status = MagicMock()
        client.client.put = AsyncMock(return_value=fallback_resp)

        await client.reload_config("mode: rule\n")
        client.client.put.assert_awaited_once_with("/configs?force=true", json={"payload": "mode: rule\n"})

    async def test_smart_endpoints_live_and_graceful_fallback(self):
        admin = {"id": 1, "username": "admin", "role": "admin"}
        sample_snapshot = {
            "algorithm": "contextual-bandit-v1",
            "totalDecisions": 42,
            "totalFailovers": 2,
            "trackedSites": 7,
            "telemetryCount": 42,
            "evaluation": {
                "samples": 40,
                "smartSuccessRate": 97.5,
                "smartAvgTtfbMs": 142.3,
                "smartP50TtfbMs": 128.0,
                "smartP95TtfbMs": 260.5,
                "savedVsUrlTestMs": 68.4,
            },
            "groups": [],
        }

        with patch.object(main.mihomo, "smart_status", AsyncMock(return_value=sample_snapshot)):
            res = await main.smart_status(admin)
        self.assertTrue(res["available"])
        self.assertEqual(res["totalDecisions"], 42)
        self.assertEqual(res["evaluation"]["savedVsUrlTestMs"], 68.4)

        with patch.object(main.mihomo, "smart_status", AsyncMock(side_effect=httpx.ConnectError("offline"))):
            offline = await main.smart_status(admin)
        self.assertFalse(offline["available"])
        self.assertEqual(offline["groups"], [])

        with (
            patch.object(main.mihomo, "smart_reset", AsyncMock(return_value={"ok": True, "snapshot": sample_snapshot})),
            patch.object(main, "_record_gateway_event"),
        ):
            reset_res = await main.smart_reset(SmartResetRequest(group="🇺🇸 美国智能"), admin)
        self.assertTrue(reset_res["ok"])

        jsonl_bytes = b'{"group":"US","node":"US-1","ttfbMs":120}\n'
        with patch.object(
            main.mihomo,
            "smart_telemetry",
            AsyncMock(return_value=(jsonl_bytes, "application/x-ndjson; charset=utf-8")),
        ):
            resp = await main.smart_telemetry("jsonl", admin)
        self.assertEqual(resp.body, jsonl_bytes)
        self.assertIn("egresscope-smart-telemetry.jsonl", resp.headers["content-disposition"])

    async def test_strategy_payload_recognizes_smart_group_type(self):
        proxies = {
            "🇺🇸 美国": {"type": "Selector", "all": ["🇺🇸 美国智能", "🇺🇸 美国最佳", "🇺🇸 美国均衡"], "now": "🇺🇸 美国智能"},
            "🇺🇸 美国智能": {"type": "Smart", "all": ["US-A", "US-B"], "now": "US-A", "smart": True},
            "🇺🇸 美国最佳": {"type": "URLTest", "all": ["US-A", "US-B"], "now": "US-A"},
            "🇺🇸 美国均衡": {"type": "LoadBalance", "all": ["US-A", "US-B"]},
            "US-A": {"type": "SS", "alive": True, "history": [{"delay": 110}]},
            "US-B": {"type": "SS", "alive": True, "history": [{"delay": 180}]},
        }
        with (
            patch.object(main.mihomo, "get", AsyncMock(return_value={"proxies": proxies})),
            patch.object(main, "_config_group_order", return_value=list(proxies)),
        ):
            payload = await main.strategy_payload()
        us_group = next(g for g in payload["primary"] if g["id"] == "🇺🇸 美国")
        smart_child = next(c for c in us_group["children"] if c["id"] == "🇺🇸 美国智能")
        self.assertEqual(smart_child["type"], "Smart")
        self.assertEqual(smart_child["modeLabel"], "智能选路")
        self.assertFalse(smart_child["selectable"])

    def test_usage_flow_normalizes_to_four_aligned_stages_without_duplicate_exits(self):
        rows = [
            {"rule": "国内IP", "chain": '["🎯 全球直连","DIRECT"]', "up": 100, "down": 400},
            {"rule": "直连域名", "chain": '["DIRECT"]', "up": 50, "down": 150},
            {"rule": "漏网之鱼", "chain": '["🐟 漏网之鱼","🚀 节点选择","🇺🇸 美国","🇺🇸 美国最佳","US-01"]', "up": 200, "down": 800},
            {"rule": "AI", "chain": '["💬 Ai平台","🇺🇸 美国","🇺🇸 美国智能","US-01"]', "up": 150, "down": 350},
        ]
        flow = main._usage_flow("ssslab-login-1", rows)
        stages = {node["stage"] for node in flow["nodes"]}
        self.assertEqual(stages, {0, 1, 2, 3})
        # DIRECT and US-01 must each appear ONCE in stage 3 (exit column) with zero duplicates.
        stage3_names = [node["name"] for node in flow["nodes"] if node["stage"] == 3]
        self.assertEqual(stage3_names.count("DIRECT"), 1)
        self.assertEqual(stage3_names.count("US-01"), 1)


if __name__ == "__main__":
    unittest.main()
