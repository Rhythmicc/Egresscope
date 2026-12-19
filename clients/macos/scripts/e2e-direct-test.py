#!/usr/bin/env python3
"""Isolated end-to-end verification for standalone Egresscope macOS subscription + local YAML profiles."""

import http.server
import json
import os
import shutil
import signal
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

ROOT_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
DAEMON_BIN = os.path.join(ROOT_DIR, "dist", "Egresscope.app", "Contents", "MacOS", "egresscoped")
CORE_DIR = os.path.join(ROOT_DIR, "dist", "Egresscope.app", "Contents", "Resources", "core")

SECRET_TOKEN = "secret_sub_token_949494"
SECRET_TOKEN_V2 = "secret_edited_token_525252"


def main():
    assert os.path.isfile(DAEMON_BIN), f"Missing daemon binary: {DAEMON_BIN}"

    state = {"version": 1}

    class SubHandler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path.startswith(f"/sub/{SECRET_TOKEN}/clash.yaml"):
                if state["version"] == 1:
                    yaml_body = (
                        "mixed-port: 7890\n"
                        "mode: rule\n"
                        "proxies:\n"
                        "  - name: Tokyo-AnyTLS\n"
                        "    type: anytls\n"
                        "    server: 198.51.100.10\n"
                        "    port: 443\n"
                        "    password: demo-anytls-pass\n"
                        "  - name: SG-SS\n"
                        "    type: ss\n"
                        "    server: 198.51.100.11\n"
                        "    port: 8388\n"
                        "    cipher: aes-128-gcm\n"
                        "    password: demo-ss-pass\n"
                        "proxy-groups:\n"
                        "  - name: Proxy\n"
                        "    type: select\n"
                        "    proxies:\n"
                        "      - Tokyo-AnyTLS\n"
                        "      - SG-SS\n"
                        "      - DIRECT\n"
                        "rules:\n"
                        "  - MATCH,Proxy\n"
                    ).encode("utf-8")
                else:
                    yaml_body = (
                        "mixed-port: 7890\n"
                        "mode: rule\n"
                        "proxies:\n"
                        "  - name: HK-VLESS\n"
                        "    type: vless\n"
                        "    server: 198.51.100.12\n"
                        "    port: 443\n"
                        "    uuid: 00000000-0000-0000-0000-000000000001\n"
                        "proxy-groups:\n"
                        "  - name: Proxy\n"
                        "    type: select\n"
                        "    proxies:\n"
                        "      - HK-VLESS\n"
                        "      - DIRECT\n"
                        "rules:\n"
                        "  - MATCH,Proxy\n"
                    ).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/yaml")
                self.send_header("Content-Disposition", 'attachment; filename="Egresscope-Sub.yaml"')
                self.send_header("Subscription-Userinfo", "upload=1024; download=4096; total=104857600; expire=1893456000")
                self.end_headers()
                self.wfile.write(yaml_body)
                return
            if self.path.startswith(f"/sub/{SECRET_TOKEN_V2}/clash.yaml"):
                yaml_body = (
                    "mixed-port: 7890\n"
                    "mode: rule\n"
                    "proxies:\n"
                    "  - name: US-VLESS\n"
                    "    type: vless\n"
                    "    server: 198.51.100.30\n"
                    "    port: 443\n"
                    "    uuid: 00000000-0000-0000-0000-000000000002\n"
                    "  - name: DE-Trojan\n"
                    "    type: trojan\n"
                    "    server: 198.51.100.31\n"
                    "    port: 443\n"
                    "    password: demo-de-pass\n"
                    "proxy-groups:\n"
                    "  - name: Proxy\n"
                    "    type: select\n"
                    "    proxies:\n"
                    "      - US-VLESS\n"
                    "      - DE-Trojan\n"
                    "      - DIRECT\n"
                    "rules:\n"
                    "  - MATCH,Proxy\n"
                ).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/yaml")
                self.send_header("Content-Disposition", 'attachment; filename="Egresscope-Sub-V2.yaml"')
                self.send_header("Subscription-Userinfo", "upload=2048; download=8192; total=209715200; expire=1924992000")
                self.end_headers()
                self.wfile.write(yaml_body)
                return
            self.send_response(404)
            self.end_headers()

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), SubHandler)
    sub_port = srv.server_address[1]
    threading.Thread(target=srv.serve_forever, daemon=True).start()

    data_dir = tempfile.mkdtemp(prefix="egresscope-direct-e2e-")
    ipc_port = 19398
    mixed_port = 17991
    ctrl_port = 19390

    with open(os.path.join(data_dir, "state.json"), "w") as f:
        json.dump(
            {
                "activeProfileId": "",
                "profiles": [],
                "settings": {
                    "mode": "rule",
                    "mixedPort": mixed_port,
                    "allowLan": False,
                    "systemProxy": False,
                    "tunEnabled": False,
                    "tunStack": "mixed",
                    "logLevel": "info",
                    "controllerAddr": f"127.0.0.1:{ctrl_port}",
                },
                "controllerSecret": "e2e-direct-secret",
            },
            f,
        )

    proc = subprocess.Popen(
        [DAEMON_BIN, "-mode", "user", "-data-dir", data_dir, "-ipc-port", str(ipc_port), "-core-dir", CORE_DIR],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def api_req(method: str, path: str, body=None, token=None):
        data = json.dumps(body).encode("utf-8") if body is not None else None
        r = urllib.request.Request(f"http://127.0.0.1:{ipc_port}{path}", data=data, method=method)
        if token:
            r.add_header("Authorization", f"Bearer {token}")
        if data is not None:
            r.add_header("Content-Type", "application/json")
        try:
            with opener.open(r, timeout=10) as resp:
                raw = resp.read().decode("utf-8")
                return resp.status, json.loads(raw), raw
        except urllib.error.HTTPError as e:
            raw = e.read().decode("utf-8")
            return e.code, json.loads(raw), raw

    try:
        rt = None
        for _ in range(60):
            rt_path = os.path.join(data_dir, "runtime.json")
            if os.path.exists(rt_path):
                with open(rt_path) as f:
                    rt = json.load(f)
                try:
                    c, h, _ = api_req("GET", "/health")
                    if c == 200 and h.get("ok"):
                        break
                except Exception:
                    pass
            time.sleep(0.15)
        assert rt is not None, "runtime.json missing"
        token = rt["ipcToken"]
        print(f"[e2e-direct] Daemon healthy (pid={rt['pid']})")

        # 1. Reject loopback-only YAML on Mac.
        c, err_b, _ = api_req(
            "POST",
            "/api/v1/profiles",
            {
                "name": "BadLoopback",
                "kind": "local_yaml",
                "yaml": "proxies:\n  - {name: Loopback-Node, type: socks5, server: 127.0.0.1, port: 7891}\nrules:\n  - MATCH,DIRECT\n",
            },
            token=token,
        )
        assert c == 400 and err_b.get("code") == "invalid_yaml", f"Expected 400 invalid_yaml, got {c} {err_b}"
        print("[e2e-direct] PASS 1: Loopback-only YAML rejected cleanly")

        # 2. Import subscription with AnyTLS + SS nodes and verify token redaction.
        sub_url = f"http://127.0.0.1:{sub_port}/sub/{SECRET_TOKEN}/clash.yaml?token={SECRET_TOKEN}"
        c, main_sub, raw = api_req(
            "POST",
            "/api/v1/profiles",
            {"name": "主订阅", "kind": "subscription", "url": sub_url},
            token=token,
        )
        assert c == 201 and main_sub["nodeCount"] == 2 and main_sub["kind"] == "subscription", f"Import failed: {c} {main_sub}"
        assert SECRET_TOKEN not in raw, f"Token leaked in POST response: {raw}"
        time.sleep(0.35)

        c, proxies_resp, _ = api_req("GET", "/api/v1/proxies", token=token)
        assert c == 200
        px = proxies_resp["proxies"]
        assert "Proxy" not in px, "Upstream subscription group 'Proxy' must be replaced by Egresscope template"
        for req_group in ["🚀 节点选择", "🔧 手动切换", "🇯🇵 日本", "🇯🇵 日本最佳", "🇸🇬 新加坡", "🇸🇬 新加坡最佳", "🎯 全球直连", "🐟 漏网之鱼"]:
            assert req_group in px, f"Missing canonical template group {req_group}"
        assert "Tokyo-AnyTLS" in px["🇯🇵 日本最佳"]["all"]
        assert "Tokyo-AnyTLS" in px["🔧 手动切换"]["all"]
        assert "SG-SS" in px["🇸🇬 新加坡最佳"]["all"]
        assert "SG-SS" in px["🔧 手动切换"]["all"]
        assert px["Tokyo-AnyTLS"]["type"] == "AnyTLS"
        print("[e2e-direct] PASS 2: Egresscope template loaded AnyTLS (JP) + SS (SG) cleanly & redacted token")

        # 3. Node selection + subscription refresh.
        manual_encoded = urllib.parse.quote("🔧 手动切换", safe="")
        c, _, sel_raw = api_req("PUT", f"/api/v1/proxies/{manual_encoded}", {"name": "SG-SS"}, token=token)
        assert c == 200, f"Node select failed: {c} {sel_raw}"
        state["version"] = 2
        c, refreshed, raw_ref = api_req("POST", f"/api/v1/profiles/{main_sub['id']}/update", token=token)
        assert c == 200 and refreshed["nodeCount"] == 1 and SECRET_TOKEN not in raw_ref
        time.sleep(0.35)
        c, proxies_after_ref, _ = api_req("GET", "/api/v1/proxies", token=token)
        px_ref = proxies_after_ref["proxies"]
        assert "HK-VLESS" in px_ref
        assert "HK-VLESS" in px_ref.get("🇭🇰 香港最佳", {}).get("all", [])
        assert "🇭🇰 香港" in px_ref
        print("[e2e-direct] PASS 3: Live node switch + subscription refresh updated Mihomo to HK VLESS template")

        # 4. Import local YAML file directly & switch between subscription and local YAML.
        local_yaml = (
            "proxies:\n"
            "  - name: Local-Trojan\n"
            "    type: trojan\n"
            "    server: 198.51.100.20\n"
            "    port: 443\n"
            "    password: demo\n"
            "proxy-groups:\n"
            "  - name: LocalGroup\n"
            "    type: select\n"
            "    proxies: [Local-Trojan, DIRECT]\n"
            "rules:\n"
            "  - MATCH,LocalGroup\n"
        )
        c, local_prof, _ = api_req(
            "POST",
            "/api/v1/profiles",
            {"name": "本地 YAML", "kind": "local_yaml", "yaml": local_yaml},
            token=token,
        )
        assert c == 201 and local_prof["kind"] == "local_yaml"
        time.sleep(0.35)
        c, p_local, _ = api_req("GET", "/api/v1/proxies", token=token)
        px_local = p_local["proxies"]
        assert "LocalGroup" not in px_local, "Upstream 'LocalGroup' must be replaced by Egresscope template"
        assert "Local-Trojan" in px_local.get("🔧 手动切换", {}).get("all", [])
        assert "Local-Trojan" in px_local.get("🌐 其他最佳", {}).get("all", [])
        assert "🌐 其他" in px_local

        # Verify zero token echo across status, profiles, logs; verify seq on logs and 0600 permissions.
        for ep in ["/api/v1/status", "/api/v1/profiles", "/api/v1/logs"]:
            sc, body_j, txt = api_req("GET", ep, token=token)
            assert sc == 200 and SECRET_TOKEN not in txt, f"Token leaked in {ep}"
            if ep == "/api/v1/logs":
                assert len(body_j["logs"]) > 0 and body_j["logs"][0].get("seq", 0) >= 1
        assert (os.stat(os.path.join(data_dir, "state.json")).st_mode & 0o777) == 0o600
        assert (os.stat(os.path.join(data_dir, "config.yaml")).st_mode & 0o777) == 0o600
        print("[e2e-direct] PASS 4: Local YAML import, template isolation, 0600 perms, seq logs & zero token echo verified")

        # 5. Delete active local YAML -> automatic fallback to subscription.
        c, del_resp, _ = api_req("DELETE", f"/api/v1/profiles/{local_prof['id']}", token=token)
        assert c == 200 and del_resp["activeProfileId"] == main_sub["id"]
        time.sleep(0.35)
        c, p_fb, _ = api_req("GET", "/api/v1/proxies", token=token)
        assert "HK-VLESS" in p_fb["proxies"].get("🔧 手动切换", {}).get("all", [])
        print("[e2e-direct] PASS 5: Automatic fallback on active profile deletion verified")

        # 6. Edit existing profile: rename-only, URL update + live reload, cross-kind 400, 404, zero token echo.
        c, not_found_err, _ = api_req("PUT", "/api/v1/profiles/nonexistent-id", {"name": "Ghost"}, token=token)
        assert c == 404 and not_found_err.get("code") == "not_found", f"Expected 404 not_found, got {c} {not_found_err}"

        c, cross_err, _ = api_req(
            "PUT",
            f"/api/v1/profiles/{main_sub['id']}",
            {"name": "CrossKind", "yaml": local_yaml},
            token=token,
        )
        assert c == 400 and cross_err.get("code") == "invalid_operation", f"Expected 400 invalid_operation, got {c} {cross_err}"

        c, renamed_sub, raw_rename = api_req(
            "PUT",
            f"/api/v1/profiles/{main_sub['id']}",
            {"name": "主订阅-已重命名"},
            token=token,
        )
        assert c == 200 and renamed_sub["name"] == "主订阅-已重命名" and renamed_sub["nodeCount"] == 1, f"Rename failed: {c} {renamed_sub}"
        assert SECRET_TOKEN not in raw_rename, f"Token leaked on rename: {raw_rename}"

        sub_url_v2 = f"http://127.0.0.1:{sub_port}/sub/{SECRET_TOKEN_V2}/clash.yaml?token={SECRET_TOKEN_V2}"
        c, edited_sub, raw_edit = api_req(
            "PUT",
            f"/api/v1/profiles/{main_sub['id']}",
            {"name": "主订阅-新地址", "url": sub_url_v2},
            token=token,
        )
        assert c == 200 and edited_sub["name"] == "主订阅-新地址" and edited_sub["nodeCount"] == 2, f"URL edit failed: {c} {edited_sub}"
        assert SECRET_TOKEN not in raw_edit and SECRET_TOKEN_V2 not in raw_edit, f"Token leaked on PUT edit: {raw_edit}"
        time.sleep(0.35)
        c, proxies_after_edit, _ = api_req("GET", "/api/v1/proxies", token=token)
        px_edit = proxies_after_edit["proxies"]
        assert "US-VLESS" in px_edit.get("🔧 手动切换", {}).get("all", []), f"US-VLESS missing after URL edit: {px_edit.keys()}"
        assert "DE-Trojan" in px_edit.get("🔧 手动切换", {}).get("all", []), f"DE-Trojan missing after URL edit: {px_edit.keys()}"
        assert "US-VLESS" in px_edit.get("🇺🇸 美国最佳", {}).get("all", [])
        assert "DE-Trojan" in px_edit.get("🇩🇪 德国最佳", {}).get("all", [])
        for ep in ["/api/v1/status", "/api/v1/profiles", "/api/v1/logs"]:
            sc, _, txt = api_req("GET", ep, token=token)
            assert sc == 200 and SECRET_TOKEN not in txt and SECRET_TOKEN_V2 not in txt, f"Token leaked in {ep} after edit"
        print("[e2e-direct] PASS 6: PUT /api/v1/profiles/{id} rename, URL update, live reload & zero token echo verified")

        # 7. GeoIP status endpoint + invalid import rejection.
        c, geo_st, _ = api_req("GET", "/api/v1/geoip", token=token)
        assert c == 200 and geo_st.get("available") is True, f"Expected available geoip, got {c} {geo_st}"
        assert geo_st.get("fileName") == "geoip.metadb" and geo_st.get("size", 0) > 0, f"Unexpected geoip payload: {geo_st}"
        assert geo_st.get("geoAutoUpdate") is True and geo_st.get("geoUpdateInterval") == 24
        c, full_st, _ = api_req("GET", "/api/v1/status", token=token)
        assert c == 200 and full_st.get("geoip", {}).get("available") is True

        bad_req = urllib.request.Request(
            f"http://127.0.0.1:{ipc_port}/api/v1/geoip/import",
            data=b"invalid-mmdb-bytes",
            method="POST",
        )
        bad_req.add_header("Authorization", f"Bearer {token}")
        bad_req.add_header("Content-Type", "application/octet-stream")
        try:
            with opener.open(bad_req, timeout=10) as resp:
                raise AssertionError(f"Expected 400 rejecting invalid geoip, got {resp.status}")
        except urllib.error.HTTPError as e:
            err_geo = json.loads(e.read().decode("utf-8"))
            assert e.code == 400 and err_geo.get("code") == "invalid_geoip", f"Unexpected error on invalid geoip: {e.code} {err_geo}"
        print("[e2e-direct] PASS 7: GeoIP status & invalid import validation verified")

        # 8. Clean SIGTERM shutdown.
        proc.send_signal(signal.SIGTERM)
        rc = proc.wait(timeout=8)
        assert rc == 0 and not os.path.exists(os.path.join(data_dir, "runtime.json"))
        print("[e2e-direct] PASS 8: Clean SIGTERM shutdown & cleanup OK")
    finally:
        srv.shutdown()
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        shutil.rmtree(data_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
