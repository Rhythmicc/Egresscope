from dataclasses import replace
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import server.main as server_main
from server.main import RuleWorkspace


class RuleWorkspaceReorderTests(unittest.TestCase):
    def setUp(self):
        self._directory = tempfile.TemporaryDirectory()
        self.data_dir = Path(self._directory.name)
        self.base_cfg = self.data_dir / "config.yaml"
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
            '{"ruleSets": ['
            '{"id": "rs-1", "name": "One", "url": "https://example.com/1.list", "policy": "🚀 节点选择", "enabled": true, "interval": 86400, "behavior": "classical", "format": "text"},'
            '{"id": "rs-2", "name": "Two", "url": "https://example.com/2.list", "policy": "🎯 全球直连", "enabled": true, "interval": 86400, "behavior": "classical", "format": "text"},'
            '{"id": "rs-3", "name": "Three", "url": "https://example.com/3.list", "policy": "🚀 节点选择", "enabled": true, "interval": 86400, "behavior": "classical", "format": "text"}'
            ']}',
            encoding="utf-8",
        )
        self.patched_settings = replace(
            server_main.settings,
            data_dir=self.data_dir,
            config_path=self.base_cfg,
            default_rule_sets_path=self.default_rules,
        )

    def tearDown(self):
        self._directory.cleanup()

    def test_reorder_rule_sets_validates_permutation_and_persists_order(self):
        with (
            patch.object(server_main, "settings", self.patched_settings),
            patch.object(server_main.subscriptions, "overlay_config", side_effect=lambda cfg: cfg),
        ):
            ws = RuleWorkspace()
            summary = ws.summary()
            self.assertEqual([r["id"] for r in summary["ruleSets"]], ["rs-1", "rs-2", "rs-3"])

            ws.reorder_rule_sets(["rs-3", "rs-1", "rs-2"])
            after = ws.summary()
            self.assertEqual([r["id"] for r in after["ruleSets"]], ["rs-3", "rs-1", "rs-2"])
            self.assertEqual(after["revision"], 2)

            with self.assertRaises(ValueError):
                ws.reorder_rule_sets(["rs-3", "rs-1"])
            with self.assertRaises(ValueError):
                ws.reorder_rule_sets(["rs-3", "rs-1", "rs-unknown"])

    def test_move_custom_rule_reorders_within_same_placement(self):
        with (
            patch.object(server_main, "settings", self.patched_settings),
            patch.object(server_main.subscriptions, "overlay_config", side_effect=lambda cfg: cfg),
        ):
            ws = RuleWorkspace()
            r1 = ws.add_custom_rule("DOMAIN,a.example,DIRECT", "before", "A")
            r2 = ws.add_custom_rule("DOMAIN,b.example,DIRECT", "after", "B")
            r3 = ws.add_custom_rule("DOMAIN,c.example,DIRECT", "before", "C")

            ws.move_custom_rule(r3["id"], "up")
            before_ids = [r["id"] for r in ws.summary()["customRules"] if r["placement"] == "before"]
            after_ids = [r["id"] for r in ws.summary()["customRules"] if r["placement"] == "after"]
            self.assertEqual(before_ids, [r3["id"], r1["id"]])
            self.assertEqual(after_ids, [r2["id"]])

    def test_default_rule_sets_matches_shared_catalog(self):
        repo_root = Path(__file__).resolve().parents[3]
        docker_catalog = Path(__file__).resolve().parents[1] / "server" / "default-rule-sets.json"
        docker_bytes = docker_catalog.read_bytes()
        for other in (
            repo_root / "shared" / "default-rule-sets.json",
            repo_root / "clients" / "core" / "config" / "default_rule_sets.json",
        ):
            if other.exists():
                self.assertEqual(
                    docker_bytes,
                    other.read_bytes(),
                    f"default rule-sets catalog drifted between {docker_catalog} and {other}",
                )


if __name__ == "__main__":
    unittest.main()
