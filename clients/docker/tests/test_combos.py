import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import yaml

from server.database import connect, migrate
import server.main as server_main
from server.main import ComboStore, _subscription_region


def _user(user_id: int, role: str) -> dict:
    return {"id": user_id, "role": role}


class ComboStoreTests(unittest.TestCase):
    def setUp(self):
        self._directory = tempfile.TemporaryDirectory()
        self.data_dir = Path(self._directory.name)
        self.database = self.data_dir / "egresscope.db"
        with connect(self.database) as connection:
            migrate(connection)
            connection.executemany(
                "INSERT INTO users(id,username,password_hash,role,allowed_devices,created_at) VALUES(?,?,?,?,?,?)",
                [
                    (1, "alice", "x", "viewer", "[]", 0),
                    (2, "bob", "x", "viewer", "[]", 0),
                    (3, "root", "x", "admin", "[]", 0),
                ],
            )
            connection.executemany(
                """
                INSERT INTO subscriptions(id,owner_id,name,url,interval_seconds,enabled,gateway_enabled,payload_json,raw_payload_json,usage_json,delivery_token,node_count,created_at,updated_at)
                VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
                """,
                [
                    (
                        "sub-a",
                        1,
                        "Alpha",
                        "https://a.example/sub",
                        3600,
                        1,
                        0,
                        json.dumps(
                            [
                                {"name": "🇺🇸 Los Angeles 01", "type": "ss", "server": "1.1.1.1", "port": 443},
                                {"name": "🇭🇰 Hong Kong 01", "type": "ss", "server": "1.1.1.2", "port": 443},
                            ]
                        ),
                        "[]",
                        "{}",
                        "ta",
                        2,
                        0,
                        0,
                    ),
                    (
                        "sub-b",
                        2,
                        "Beta",
                        "https://b.example/sub",
                        3600,
                        1,
                        0,
                        json.dumps(
                            [
                                {"name": "🇺🇸 Los Angeles 01", "type": "ss", "server": "2.2.2.1", "port": 443},
                                {"name": "🇯🇵 Tokyo 01", "type": "ss", "server": "2.2.2.2", "port": 443},
                            ]
                        ),
                        "[]",
                        "{}",
                        "tb",
                        2,
                        0,
                        0,
                    ),
                ],
            )
        self.db_factory = lambda: connect(self.database)
        self.store = ComboStore(self.db_factory)

    def tearDown(self):
        self._directory.cleanup()

    def test_viewer_can_create_combo_from_own_subscriptions(self):
        combo = self.store.create(_user(1, "viewer"), "我的组合", ["sub-a"])
        self.assertEqual(combo["ownerId"], 1)
        self.assertEqual(combo["pool"]["nodeCount"], 2)
        self.assertTrue(combo["deliveryPaths"]["clash"].startswith("/sub/combo/"))
        self.assertTrue(combo["deliveryPaths"]["surge"].endswith("/surge.conf"))

    def test_viewer_cannot_include_another_users_subscription(self):
        with self.assertRaises(ValueError):
            self.store.create(_user(1, "viewer"), "越权", ["sub-b"])

    def test_viewer_cannot_modify_or_delete_another_users_combo(self):
        combo = self.store.create(_user(3, "admin"), "管理组合", ["sub-a", "sub-b"])
        with self.assertRaises(KeyError):
            self.store.update(combo["id"], _user(2, "viewer"), {"name": "劫持"})
        with self.assertRaises(KeyError):
            self.store.delete(combo["id"], _user(2, "viewer"))
        with self.assertRaises(KeyError):
            self.store.rotate_token(combo["id"], _user(2, "viewer"))

    def test_viewer_list_only_contains_own_combos(self):
        self.store.create(_user(1, "viewer"), "Alice Combo", ["sub-a"])
        self.store.create(_user(2, "viewer"), "Bob Combo", ["sub-b"])
        self.assertEqual([item["name"] for item in self.store.list(_user(1, "viewer"))], ["Alice Combo"])
        self.assertEqual(len(self.store.list(_user(3, "admin"))), 2)

    def test_provider_prefix_preserves_flag_and_region_classification(self):
        combo = self.store.create(_user(3, "admin"), "合并", ["sub-a", "sub-b"], prefix_mode="provider")
        nodes, by_sub = self.store.resolve_nodes(combo["id"])
        names = [item["name"] for item in nodes]
        self.assertEqual(len(names), 4)
        self.assertEqual(len(set(names)), 4)
        self.assertIn("🇺🇸 [Alpha] Los Angeles 01", names)
        self.assertIn("🇺🇸 [Beta] Los Angeles 01", names)
        self.assertIn("🇯🇵 [Beta] Tokyo 01", names)
        for node_name in names:
            self.assertIsNotNone(_subscription_region(node_name))
        self.assertEqual(len(by_sub["sub-a"]), 2)
        self.assertEqual(len(by_sub["sub-b"]), 2)

    def test_auto_prefix_only_disambiguates_colliding_names(self):
        combo = self.store.create(_user(3, "admin"), "自动去重", ["sub-a", "sub-b"], prefix_mode="auto")
        nodes, _ = self.store.resolve_nodes(combo["id"])
        names = [item["name"] for item in nodes]
        self.assertIn("🇺🇸 [Alpha] Los Angeles 01", names)
        self.assertIn("🇺🇸 [Beta] Los Angeles 01", names)
        self.assertIn("🇭🇰 Hong Kong 01", names)
        self.assertIn("🇯🇵 Tokyo 01", names)

    def test_delivery_generates_complete_clash_and_surge_profiles(self):
        combo = self.store.create(_user(3, "admin"), "合并交付", ["sub-a", "sub-b"])
        token = combo["deliveryPaths"]["clash"].split("/")[-2]
        clash_yaml = yaml.safe_load(self.store.delivery(token, "clash"))
        self.assertEqual(len(clash_yaml["proxies"]), 4)
        proxy_names = [p["name"] for p in clash_yaml["proxies"]]
        self.assertIn("🇺🇸 [Alpha] Los Angeles 01", proxy_names)
        self.assertIn("🇯🇵 [Beta] Tokyo 01", proxy_names)
        surge_conf = self.store.delivery(token, "surge", "https://proxy.example/sub/combo/t/surge.conf")
        self.assertIn("[Proxy]", surge_conf)
        self.assertIn("🇺🇸 [Alpha] Los Angeles 01", surge_conf)

    def test_gateway_activation_additive_multi_subscription_and_combo_sync(self):
        combo = self.store.create(_user(3, "admin"), "网关组合", ["sub-a", "sub-b"])
        with (
            patch.object(server_main, "_db", self.db_factory),
            patch.object(server_main, "combos", self.store),
            patch.object(server_main.g94_store, "_db", self.db_factory),
        ):
            # Single active subscription preserves original node names verbatim.
            server_main.subscriptions.activate("sub-a")
            self.assertEqual(server_main.subscriptions.gateway_ids(), ["sub-a"])
            self.assertIsNone(self.store.gateway_id())
            single_nodes, _, _ = server_main.subscriptions.resolve_gateway_nodes()
            self.assertEqual([n["name"] for n in single_nodes], ["🇺🇸 Los Angeles 01", "🇭🇰 Hong Kong 01"])
            pool_single = server_main.subscriptions.gateway_pool_summary()
            self.assertTrue(pool_single["active"])
            self.assertFalse(pool_single["multi"])

            # Activating a second subscription is ADDITIVE (both active in unified hybrid pool).
            server_main.subscriptions.activate("sub-b")
            self.assertEqual(set(server_main.subscriptions.gateway_ids()), {"sub-a", "sub-b"})
            self.assertEqual(server_main._active_subscription_ids(), {"sub-a", "sub-b"})
            src_name, src_kind, node_map = server_main._active_subscription_node_map()
            self.assertEqual(src_kind, "pool")
            self.assertIn("混合池", src_name)
            self.assertEqual(set(node_map.keys()), {"sub-a", "sub-b"})

            # Summary reflects hybrid pool and provides persistent delivery paths.
            listing = server_main.subscriptions.list(_user(3, "admin"))
            self.assertEqual(listing["summary"]["gateway"], "混合池 · 2 个订阅")
            self.assertEqual(listing["summary"]["gatewayCount"], 2)

            pool = server_main.subscriptions.gateway_pool_summary()
            self.assertTrue(pool["active"])
            self.assertTrue(pool["multi"])
            self.assertEqual(pool["nodeCount"], 4)
            token = pool["deliveryPaths"]["clash"].split("/")[-2]
            clash_yaml = yaml.safe_load(server_main.subscriptions.gateway_pool_delivery(token, "clash"))
            self.assertEqual(len(clash_yaml["proxies"]), 4)
            surge_conf = server_main.subscriptions.gateway_pool_delivery(token, "surge", "https://proxy.example/sub/gateway/t/surge.conf")
            self.assertIn("🇺🇸 [Alpha] Los Angeles 01", surge_conf)
            self.assertIn("🇯🇵 [Beta] Tokyo 01", surge_conf)

            # Rotate token invalidates old token.
            rotated = server_main.subscriptions.rotate_gateway_pool_token()
            new_token = rotated["deliveryPaths"]["clash"].split("/")[-2]
            self.assertNotEqual(new_token, token)
            with self.assertRaises(KeyError):
                server_main.subscriptions.gateway_pool_delivery(token, "clash")
            self.assertIn("proxies", yaml.safe_load(server_main.subscriptions.gateway_pool_delivery(new_token, "clash")))

            # Overlay config merges nodes from both providers into regional groups.
            base_cfg = {
                "proxies": [
                    {"name": "Old US", "type": "ss", "server": "0.0.0.1", "port": 1},
                    {"name": "Old JP", "type": "ss", "server": "0.0.0.2", "port": 2},
                ],
                "proxy-groups": [
                    {"name": "🇺🇸 美国智能", "type": "smart", "proxies": ["Old US"]},
                    {"name": "🇯🇵 日本智能", "type": "smart", "proxies": ["Old JP"]},
                ],
            }
            overlaid = server_main.subscriptions.overlay_config(base_cfg)
            self.assertEqual(len(overlaid["proxies"]), 4)
            self.assertEqual(
                overlaid["proxy-groups"][0]["proxies"],
                ["🇺🇸 [Alpha] Los Angeles 01", "🇺🇸 [Beta] Los Angeles 01"],
            )
            self.assertEqual(overlaid["proxy-groups"][1]["proxies"], ["🇯🇵 [Beta] Tokyo 01"])

            # Deactivating one subscription returns cleanly to single-source mode.
            server_main.subscriptions.deactivate("sub-a")
            self.assertEqual(server_main.subscriptions.gateway_ids(), ["sub-b"])
            back_nodes, _, _ = server_main.subscriptions.resolve_gateway_nodes()
            self.assertEqual([n["name"] for n in back_nodes], ["🇺🇸 Los Angeles 01", "🇯🇵 Tokyo 01"])

            # Activating a combo syncs its member subscriptions directly into the unified gateway pool.
            synced = self.store.activate(combo["id"])
            self.assertEqual(set(synced), {"sub-a", "sub-b"})
            self.assertEqual(set(server_main.subscriptions.gateway_ids()), {"sub-a", "sub-b"})
            self.assertIsNone(self.store.gateway_id())

    def test_g94_is_gateway_active_detects_second_subscription_in_pool(self):
        with (
            patch.object(server_main, "_db", self.db_factory),
            patch.object(server_main, "combos", self.store),
            patch.object(server_main.g94_store, "_db", self.db_factory),
        ):
            server_main.g94_store.save(subscription_id="sub-b")
            server_main.subscriptions.activate("sub-a")
            self.assertFalse(server_main.g94_store.is_gateway_active())
            server_main.subscriptions.activate("sub-b")
            self.assertTrue(server_main.g94_store.is_gateway_active())

    def test_prune_subscription_updates_and_disables_empty_gateway_combo(self):
        combo = self.store.create(_user(1, "viewer"), "单成员组合", ["sub-a"])
        with self.db_factory() as connection:
            connection.execute("UPDATE rotation_combos SET gateway_enabled = 1 WHERE id = ?", (combo["id"],))
        self.assertTrue(self.store.contains_in_gateway("sub-a"))
        affected = self.store.prune_subscription("sub-a")
        self.assertTrue(affected)
        self.assertIsNone(self.store.gateway_id())
        updated = self.store.get(combo["id"], _user(1, "viewer"))
        self.assertEqual(updated["subscriptionIds"], [])


if __name__ == "__main__":
    unittest.main()
