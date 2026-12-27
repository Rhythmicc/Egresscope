from dataclasses import replace
import tempfile
import unittest
from pathlib import Path
from unittest.mock import AsyncMock, patch

from fastapi.testclient import TestClient

import server.main as server_main
from server.main import RuleWorkspace


class DockerAgentAccessTests(unittest.TestCase):
    def setUp(self):
        self._directory = tempfile.TemporaryDirectory()
        self.data_dir = Path(self._directory.name)
        self.base_cfg = self.data_dir / "config.yaml"
        self.managed_cfg = self.data_dir / "managed.yaml"
        self.base_cfg.write_text(
            """
proxies:
  - name: "🇺🇸 US 01"
    type: ss
    server: 1.1.1.1
    port: 443
proxy-groups:
  - name: "🚀 节点选择"
    type: select
    proxies: ["🇺🇸 US 01", "DIRECT"]
  - name: "🎯 全球直连"
    type: select
    proxies: ["DIRECT"]
  - name: "🐟 漏网之鱼"
    type: select
    proxies: ["🚀 节点选择", "DIRECT"]
rules:
  - GEOIP,CN,🎯 全球直连
  - MATCH,🐟 漏网之鱼
""",
            encoding="utf-8",
        )
        self.default_rules = self.data_dir / "default-rule-sets.json"
        self.default_rules.write_text(
            '{"ruleSets": [{"id": "rs-1", "name": "Base", "url": "https://example.com/1.list", "policy": "🚀 节点选择", "enabled": true, "interval": 86400, "behavior": "classical", "format": "text"}]}',
            encoding="utf-8",
        )
        self.patched_settings = replace(
            server_main.settings,
            data_dir=self.data_dir,
            config_path=self.base_cfg,
            managed_config_path=self.managed_cfg,
            default_rule_sets_path=self.default_rules,
            device_aliases_path=self.data_dir / "devices.json",
            session_secret="session-secret-longer-than-thirty-two-characters",
            admin_password="initial-password-long-enough",
        )

    def tearDown(self):
        self._directory.cleanup()

    def test_agent_token_lifecycle_permissions_redaction_and_rollback(self):
        with (
            patch.object(server_main, "settings", self.patched_settings),
            patch.object(server_main.subscriptions, "overlay_config", side_effect=lambda cfg: cfg),
            patch.object(server_main.mihomo, "reload_config", new=AsyncMock(return_value=None)),
            patch.object(server_main.g94_supervisor, "sync", new=AsyncMock(return_value=None)),
        ):
            auth_store = server_main.AuthStore()
            auth_store.initialize()
            admin = auth_store.authenticate("admin", "initial-password-long-enough")
            admin_cookie = auth_store.token(admin)

            ws = RuleWorkspace()
            with (
                patch.object(server_main, "auth", auth_store),
                patch.object(server_main, "rule_workspace", ws),
            ):
                client = TestClient(server_main.app)
                client.cookies.set("egresscope_session", admin_cookie)

                # 1. Human admin rotates an AI Agent token.
                tok_res = client.post("/api/agent/access/token")
                self.assertEqual(tok_res.status_code, 200)
                raw_token = tok_res.json()["token"]
                self.assertTrue(raw_token.startswith("ega_"))

                agent_client = TestClient(server_main.app)
                headers = {"Authorization": f"Bearer {raw_token}"}

                # 2. Agent can inspect policy & subscriptions (with deliveryPaths redacted).
                pol = agent_client.get("/api/agent/policy", headers=headers)
                self.assertEqual(pol.status_code, 200)
                self.assertTrue(pol.json()["isAgent"])

                subs = agent_client.get("/api/subscriptions", headers=headers)
                self.assertEqual(subs.status_code, 200)
                self.assertNotIn("deliveryPaths", subs.json().get("gatewayPool") or {})

                # 3. Agent CANNOT read credentials or modify its own policy.
                self.assertEqual(
                    agent_client.get("/api/gateway/proxy/credentials", headers=headers).status_code,
                    403,
                )
                self.assertEqual(
                    agent_client.put(
                        "/api/agent/access",
                        headers=headers,
                        json={"allowHighRisk": True},
                    ).status_code,
                    403,
                )

                # 4. High-risk rule reset is blocked by default.
                rst = agent_client.post("/api/rules/reset", headers=headers)
                self.assertEqual(rst.status_code, 403)
                self.assertEqual(rst.json()["code"], "agent_high_risk_blocked")

                # 5. Daily custom rule add + apply succeeds when gateway connectivity stays healthy.
                probe_mock = AsyncMock(side_effect=[
                    {"proxy": {"ok": True}},
                    {"proxy": {"ok": True}},
                ])
                with patch.object(server_main.health_monitor, "probe_gateway", new=probe_mock):
                    add_r = agent_client.post(
                        "/api/rules/custom",
                        headers=headers,
                        json={"content": "DOMAIN,good.example,DIRECT", "placement": "before", "note": "Good"},
                    )
                    self.assertEqual(add_r.status_code, 201)
                    app_r = agent_client.post("/api/rules/apply", headers=headers)
                    self.assertEqual(app_r.status_code, 200)

                self.assertEqual(len(ws.summary()["customRules"]), 1)

                # 6. Bad rule breaking connectivity triggers automatic rollback to the good 1-rule snapshot!
                broken_probes = AsyncMock(side_effect=[
                    {"proxy": {"ok": True}},   # pre-probe healthy
                    {"proxy": {"ok": False}},  # post-probe broken!
                ])
                with patch.object(server_main.health_monitor, "probe_gateway", new=broken_probes):
                    bad_r = agent_client.post(
                        "/api/rules/custom",
                        headers=headers,
                        json={"content": "DOMAIN-SUFFIX,anthropic.com,REJECT", "placement": "before", "note": "Break LLM"},
                    )
                    self.assertEqual(bad_r.status_code, 201)
                    self.assertEqual(len(ws.summary()["customRules"]), 2)

                    rb_res = agent_client.post("/api/rules/apply", headers=headers)
                    self.assertEqual(rb_res.status_code, 409)
                    self.assertEqual(rb_res.json()["code"], "connectivity_rollback")
                    self.assertTrue(rb_res.json()["rolledBack"])

                remaining = ws.summary()["customRules"]
                self.assertEqual(len(remaining), 1)
                self.assertEqual(remaining[0]["content"], "DOMAIN,good.example,DIRECT")

                # 7. Disabling Agent master switch blocks Agent immediately.
                dis = client.put("/api/agent/access", json={"enabled": False})
                self.assertEqual(dis.status_code, 200)
                blocked = agent_client.get("/api/agent/policy", headers=headers)
                self.assertEqual(blocked.status_code, 403)
                self.assertEqual(blocked.json()["code"], "agent_disabled")


if __name__ == "__main__":
    unittest.main()
