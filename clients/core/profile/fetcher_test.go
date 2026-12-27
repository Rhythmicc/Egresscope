package profile

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseSubscriptionUserinfo(t *testing.T) {
	up, down, total, expire := ParseSubscriptionUserinfo("upload=1024; download=2048; total=1048576; expire=1795000000")
	if up != 1024 || down != 2048 || total != 1048576 || expire != 1795000000 {
		t.Fatalf("unexpected parsed userinfo: up=%d down=%d total=%d expire=%d", up, down, total, expire)
	}
}

func TestSanitizeDisplayURLRedactsTokens(t *testing.T) {
	u1 := SanitizeDisplayURL("https://user:pass@sub.example.net/sub/eyJhbGciOiJIUzI1NiJ9secret/clash.yaml?token=supersecret123&flag=clash")
	for _, secret := range []string{"user", "pass", "eyJhbGci", "supersecret123"} {
		if strings.Contains(u1, secret) {
			t.Fatalf("SanitizeDisplayURL leaked %q in %q", secret, u1)
		}
	}
	if !strings.Contains(u1, "sub.example.net") || !strings.Contains(u1, "flag=clash") {
		t.Fatalf("SanitizeDisplayURL stripped non-sensitive parts: %q", u1)
	}

	// Keyless / raw Base64 blob queries (used by many subscription gateways) must never leak!
	u2 := SanitizeDisplayURL("https://cdn.example.co/?L2Rvd25sb2FkQ29uZmlnL0NsYXNoLmFzcHg/dD1zZWNyZXQ==")
	if strings.Contains(u2, "L2Rvd25sb2Fk") || strings.Contains(u2, "dD1zZWNyZXQ") {
		t.Fatalf("SanitizeDisplayURL leaked keyless Base64 query blob: %q", u2)
	}
	u3 := SanitizeAgentURL("https://cdn.example.co/api/v1/client/subscribe?sid=12345&urk=abcdef")
	if u3 != "https://cdn.example.co/••••" {
		t.Fatalf("unexpected SanitizeAgentURL output: %q", u3)
	}
}

func TestValidateProfileYAMLRejectsLoopbackOnlyNodes(t *testing.T) {
	loopbackYAML := `
proxies:
  - name: Local-Relay
    type: socks5
    server: 127.0.0.1
    port: 7891
proxy-groups:
  - name: Proxy
    type: select
    proxies: [Local-Relay]
rules:
  - MATCH,Proxy
`
	if _, err := ValidateProfileYAML([]byte(loopbackYAML)); err == nil || !strings.Contains(err.Error(), "回环地址") {
		t.Fatalf("expected loopback-only YAML rejected, got: %v", err)
	}

	validDirectYAML := `
proxies:
  - name: Tokyo-AnyTLS
    type: anytls
    server: jp-edge.example.net
    port: 443
    password: demo-password
  - name: SG-VLESS
    type: vless
    server: sg-edge.example.net
    port: 443
    uuid: 00000000-0000-0000-0000-000000000001
proxy-groups:
  - name: Proxy
    type: select
    proxies: [Tokyo-AnyTLS, SG-VLESS]
rules:
  - MATCH,Proxy
`
	res, err := ParseLocalYAML([]byte(validDirectYAML), "Direct Local")
	if err != nil {
		t.Fatalf("ParseLocalYAML valid YAML failed: %v", err)
	}
	if res.NodeCount != 2 || res.SourceHint != "本地 YAML" {
		t.Fatalf("unexpected local YAML result: %+v", res)
	}
}

func TestFetchSubscriptionAndErrors(t *testing.T) {
	sampleYAML := `
mixed-port: 7890
proxies:
  - name: Tokyo-01
    type: vless
    server: 198.51.100.1
    port: 443
    uuid: 00000000-0000-0000-0000-000000000001
  - name: SG-02
    type: ss
    server: 198.51.100.2
    port: 8388
    cipher: aes-128-gcm
    password: secret
proxy-groups:
  - name: Proxy
    type: select
    proxies:
      - Tokyo-01
      - SG-02
rules:
  - MATCH,Proxy
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sub/secretToken123456/clash.yaml":
			w.Header().Set("Content-Disposition", `attachment; filename="Lab-Sub.yaml"`)
			w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=3000; expire=1800000000")
			_, _ = w.Write([]byte(sampleYAML))
		case "/bad.html":
			_, _ = w.Write([]byte("<html><body>not clash yaml</body></html>"))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	fetcher := NewFetcher(5 * time.Second)
	res, err := fetcher.Fetch(context.Background(), srv.URL+"/sub/secretToken123456/clash.yaml")
	if err != nil {
		t.Fatalf("Fetch subscription failed: %v", err)
	}
	if res.SuggestedName != "Lab-Sub" || res.NodeCount != 2 {
		t.Fatalf("unexpected fetch metadata: name=%q nodes=%d", res.SuggestedName, res.NodeCount)
	}
	if res.Upload != 100 || res.Download != 200 || res.Total != 3000 || res.Expire != 1800000000 {
		t.Fatalf("unexpected usage stats: %+v", res)
	}

	if _, err := fetcher.Fetch(context.Background(), srv.URL+"/bad.html"); err == nil || !strings.Contains(err.Error(), "YAML") {
		t.Fatalf("expected YAML validation error for HTML response, got %v", err)
	}

	if _, err := fetcher.Fetch(context.Background(), srv.URL+"/denied?token=my_secret_999"); err == nil || strings.Contains(err.Error(), "my_secret_999") {
		t.Fatalf("expected error without leaking token, got %v", err)
	}

	if _, err := fetcher.Fetch(context.Background(), "ftp://127.0.0.1/file.yaml"); err == nil {
		t.Fatal("expected error for unsupported ftp scheme")
	}
}
