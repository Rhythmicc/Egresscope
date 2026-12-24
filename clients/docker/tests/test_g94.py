import json
import struct
import tempfile
import unittest
from pathlib import Path

from server.database import connect, migrate
from server.g94 import (
    G94_LINE_BASE_PORT,
    G94_SUBSCRIPTION_USER_AGENT,
    G94Store,
    G94Supervisor,
    build_mcidx,
    extract_install_script_url,
    inject_g94_direct_rules,
    is_g94_subscription_url,
    mantle_key,
    mantle_nodes_url_for,
    merge_g94_mantle_nodes,
    parse_install_script,
    parse_mantle_nodes_response,
    subscription_user_agent,
)


class G94IntegrationTests(unittest.TestCase):
    def test_extracts_and_parses_install_script(self):
        cmd = 'curl -fsSL "https://www.g94cloud.com/api/nexus/manage/install.sh?token=test-jwt" | sh'
        self.assertEqual(
            extract_install_script_url(cmd),
            "https://www.g94cloud.com/api/nexus/manage/install.sh?token=test-jwt",
        )
        script = """#!/bin/sh
NEXUS_UUID="11111111-2222-3333-4444-555555555555"
NEXUS_SECRET="g94-nexus-secret-token"
API_BASE_URL="https://www.g94cloud.com"
GATEWAY_URL="wss://frp.g94cloud.com/tunnel"
SUBSCRIPTION_URL="https://www.g94cloud.com/api/subscription/users/get_subscription?token=sub-jwt&target=clash"
"""
        parsed = parse_install_script(script)
        self.assertEqual(parsed["nexus_uuid"], "11111111-2222-3333-4444-555555555555")
        self.assertEqual(parsed["nexus_secret"], "g94-nexus-secret-token")
        self.assertEqual(parsed["api_base_url"], "https://www.g94cloud.com")
        self.assertEqual(parsed["gateway_url"], "wss://frp.g94cloud.com/tunnel")
        self.assertTrue(parsed["subscription_url"].endswith("target=clash"))

    def test_selects_official_user_agent_and_mantle_url_for_g94(self):
        g94_url = "https://www.g94cloud.com/api/subscription/users/get_subscription?token=abc.def.ghi&target=clash"
        other_url = "https://provider.example.com/sub?token=xyz"
        self.assertTrue(is_g94_subscription_url(g94_url))
        self.assertFalse(is_g94_subscription_url(other_url))
        self.assertEqual(subscription_user_agent(g94_url), G94_SUBSCRIPTION_USER_AGENT)
        self.assertEqual(subscription_user_agent(other_url), "Egresscope/1.0")
        self.assertEqual(
            mantle_nodes_url_for(g94_url),
            "https://www.g94cloud.com/api/subscription/users/get_mantle_nodes?token=abc.def.ghi",
        )

    def test_merges_mantle_nodes_preserving_flag_names_and_assigning_ports(self):
        self.assertEqual(mantle_key("🇭🇰 中国香港 特区专线"), "中国香港 特区专线")
        sub_nodes = [
            {"name": "🇭🇰 中国香港 特区专线", "type": "anytls", "server": "edge.u.g94cloud.com", "port": 28417},
            {"name": "🇯🇵 日本东京 国际专线", "type": "anytls", "server": "edge.u.g94cloud.com", "port": 34209},
        ]
        mantle_response = json.dumps(
            {
                "status": True,
                "data": [
                    {
                        "name": "中国香港 特区专线",
                        "type": "mantle",
                        "server": "edge.u.g94cloud.com",
                        "port": 25622,
                        "password": "jwt",
                        "sni": "www.microsoft.com",
                        "mode": "borrowed",
                        "public-key": "pk1",
                        "udp": True,
                    },
                    {
                        "name": "日本东京 国际专线",
                        "type": "mantle",
                        "server": "edge.u.g94cloud.com",
                        "port": 25621,
                        "password": "jwt",
                        "sni": "www.microsoft.com",
                        "mode": "borrowed",
                        "public-key": "pk2",
                        "udp": True,
                    },
                ],
            }
        ).encode("utf-8")
        mantle_nodes = parse_mantle_nodes_response(mantle_response)
        mihomo_nodes, resolved_mantle = merge_g94_mantle_nodes(sub_nodes, mantle_nodes)
        self.assertEqual(len(mihomo_nodes), 2)
        self.assertEqual(mihomo_nodes[0]["name"], "🇭🇰 中国香港 特区专线")
        self.assertEqual(mihomo_nodes[0]["type"], "socks5")
        self.assertEqual(mihomo_nodes[0]["server"], "127.0.0.1")
        self.assertEqual(mihomo_nodes[0]["port"], G94_LINE_BASE_PORT)
        self.assertEqual(mihomo_nodes[1]["port"], G94_LINE_BASE_PORT + 1)
        self.assertEqual(resolved_mantle[0]["name"], "🇭🇰 中国香港 特区专线")
        self.assertEqual(resolved_mantle[0]["port"], 25622)

    def test_builds_valid_mcidx_binary_index(self):
        mantle_nodes = [
            {
                "name": "🇭🇰 中国香港 特区专线",
                "type": "mantle",
                "server": "edge.u.g94cloud.com",
                "port": 25622,
                "local_port": 29401,
                "password": "jwt",
                "sni": "www.microsoft.com",
                "mode": "borrowed",
                "public-key": "pk1",
                "udp": True,
            }
        ]
        mci = build_mcidx(mantle_nodes)
        self.assertEqual(mci[:8], b"MCIDX\x00\x01\x00")
        num_sec, reserved = struct.unpack_from("<II", mci, 8)
        self.assertEqual(num_sec, 7)
        self.assertEqual(reserved, 0)
        header_size = 16 + num_sec * 24
        for idx in range(num_sec):
            sec_id, flags, offset, length = struct.unpack_from("<IIQQ", mci, 16 + idx * 24)
            self.assertEqual(flags, 0)
            self.assertGreaterEqual(offset, header_size)
            self.assertEqual(offset % 8, 0)
            self.assertLessEqual(offset + length, len(mci))
            if sec_id == 1:
                meta = json.loads(mci[offset : offset + length].decode("utf-8"))
                self.assertEqual(meta["listeners"][0]["port"], 29401)
                self.assertEqual(meta["listeners"][0]["proxy"], "🇭🇰 中国香港 特区专线")
                self.assertNotIn("local_port", meta["proxies"][0])
            elif sec_id == 0x1000:
                self.assertEqual(length, 2)

    def test_injects_direct_rules_and_fake_ip_filter(self):
        config = {
            "dns": {"enable": True, "fake-ip-filter": ["+.lan"]},
            "rules": ["MATCH,🚀 节点选择"],
        }
        updated = inject_g94_direct_rules(config)
        self.assertEqual(updated["rules"][0], "DOMAIN-SUFFIX,g94cloud.com,DIRECT")
        self.assertIn("+.g94cloud.com", updated["dns"]["fake-ip-filter"])

    def test_persists_and_masks_g94_settings(self):
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / "test.db"
            conn = connect(db_path)
            migrate(conn)
            conn.close()

            from contextlib import contextmanager

            @contextmanager
            def db_ctx():
                c = connect(db_path)
                try:
                    with c:
                        yield c
                finally:
                    c.close()

            store = G94Store(db_ctx)
            pub = store.save(
                enabled=True,
                tunnel_enabled=True,
                nexus_uuid="uuid-1",
                nexus_secret="secret-1",
                subscription_url="https://www.g94cloud.com/api/subscription/users/get_subscription?token=secret",
                mantle_nodes=[{"name": "🇭🇰 中国香港 特区专线", "server": "edge.u.g94cloud.com", "port": 25622, "local_port": 29401}],
            )
            self.assertTrue(pub["configured"])
            self.assertTrue(pub["secretConfigured"])
            self.assertEqual(pub["maskedSubscriptionUrl"], "https://www.g94cloud.com/••••")
            self.assertNotIn("secret-1", json.dumps(pub))
            self.assertEqual(pub["mantleNodeCount"], 1)
            self.assertFalse(pub["gatewayActive"])

            supervisor = G94Supervisor(store, Path(tmp), "http://127.0.0.1:9090", "mihomo-secret")
            self.assertEqual(supervisor._controller_port(), 19091)

            with db_ctx() as c:
                c.execute(
                    "INSERT INTO users(id, username, password_hash, role, created_at) VALUES(1, 'admin', 'x', 'admin', 1)"
                )
                c.execute(
                    "INSERT INTO subscriptions(id, owner_id, name, url, gateway_enabled, delivery_token, created_at, updated_at) "
                    "VALUES('sub-other', 1, 'Other', 'https://other.example/sub', 1, 'tok1', 1, 1)"
                )
                c.execute(
                    "INSERT INTO subscriptions(id, owner_id, name, url, gateway_enabled, delivery_token, created_at, updated_at) "
                    "VALUES('sub-g94', 1, 'G94Cloud', 'https://www.g94cloud.com/api/subscription/users/get_subscription?token=1', 0, 'tok2', 1, 1)"
                )
            store.save(subscription_id="sub-g94")
            self.assertFalse(store.is_gateway_active())

            # Disabling G94 bridge clears mantle nodes and stops direct-rule injection.
            disabled_pub = store.save(enabled=False, tunnel_enabled=False, mantle_nodes=[])
            self.assertFalse(disabled_pub["enabled"])
            self.assertEqual(disabled_pub["mantleNodeCount"], 0)
            raw_after = store.get_raw()
            self.assertFalse(bool(raw_after["enabled"] and raw_after["mantleNodes"]))

            with db_ctx() as c:
                c.execute("UPDATE subscriptions SET gateway_enabled = 0 WHERE id = 'sub-other'")
                c.execute("UPDATE subscriptions SET gateway_enabled = 1 WHERE id = 'sub-g94'")
            self.assertTrue(store.is_gateway_active())


if __name__ == "__main__":
    unittest.main()
