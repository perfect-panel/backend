package v2board

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type rec struct {
	mu    sync.Mutex
	calls map[string]string
}

func setup(t *testing.T) (*httptest.Server, *rec) {
	r := &rec{calls: map[string]string{}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Query().Get("secret_key") != "sec" {
			w.WriteHeader(403)
			return
		}
		b, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		r.calls[q.URL.Path] = string(b)
		r.mu.Unlock()
		switch q.URL.Path {
		case "/v2/server/7":
			_, _ = io.WriteString(w, `{"code":200,"msg":"success","data":{"push_interval":60,"pull_interval":30,"traffic_report_threshold":5,"protocols":[{"type":"vless","port":443,"enable":true,"security":"reality","sni":"a.example","transport":"tcp","flow":"xtls-rprx-vision","reality_server_addr":"a.example","reality_server_port":443,"reality_private_key":"PRIV","reality_public_key":"PUB","reality_short_id":"0123abcd"}]}}`)
		case "/v1/server/user":
			_, _ = io.WriteString(w, `{"users":[{"id":1,"uuid":"u-1","speed_limit":209715200,"device_limit":3},{"id":70000,"uuid":"u-2","speed_limit":0,"device_limit":0}]}`)
		case "/v1/server/alivelist":
			_, _ = io.WriteString(w, `{"alive":{"1":2,"9":0}}`)
		case "/v1/server/push", "/v1/server/online", "/v1/server/status":
			_, _ = io.WriteString(w, `{"code":200,"msg":"success"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	s := httptest.NewServer(&shim{tokenHash: sha256.Sum256([]byte("tok")), secret: func() string { return "sec" }, upstream: up.URL, client: up.Client(), beat: map[string]time.Time{}, nodes: map[string]NodeRef{"vless:7": {7, "vless"}, "v2node:7": {7, "vless"}}})
	t.Cleanup(s.Close)
	return s, r
}

func do(t *testing.T, m, u, body string, h map[string]string) (int, string, http.Header) {
	t.Helper()
	q, _ := http.NewRequest(m, u, strings.NewReader(body))
	for k, v := range h {
		q.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestAll(t *testing.T) {
	s, r := setup(t)
	q := "?token=tok&node_type=vless&node_id=7"
	uni := s.URL + "/api/v1/server/UniProxy/"
	if c, b, _ := do(t, "GET", uni+"config?node_id=7", "", nil); c != 500 || !strings.Contains(b, "token is null") {
		t.Fatal(c, b)
	}
	if c, b, _ := do(t, "GET", uni+"config?token=bad&node_id=7", "", nil); c != 500 || !strings.Contains(b, "token is error") {
		t.Fatal(c, b)
	}
	if c, b, _ := do(t, "GET", uni+"config?token=tok&node_type=vless&node_id=8", "", nil); c != 500 || !strings.Contains(b, "server is not exist") {
		t.Fatal(c, b)
	}
	if c, _, _ := do(t, "GET", uni+"config?token=tok&node_type=naive&node_id=7", "", nil); c != 501 {
		t.Fatal(c)
	}
	// 7 is the server of vless:7; trojan:7 must not get it
	if c, b, _ := do(t, "GET", uni+"config?token=tok&node_type=trojan&node_id=7", "", nil); c != 500 || !strings.Contains(b, "server is not exist") {
		t.Fatal(c, b)
	}
	if c, _, _ := do(t, "GET", uni+"config?token=tok&node_type=vless&node_id=../x", "", nil); c != 500 {
		t.Fatal(c)
	}
	c, b, h := do(t, "GET", uni+"config"+q, "", nil)
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	ts, _ := m["tls_settings"].(map[string]any)
	if c != 200 || m["tls"] != 2.0 || m["server_port"] != 443.0 || m["network"] != "tcp" || ts["server_port"] != "443" || ts["private_key"] != "PRIV" || ts["short_id"] != "0123abcd" {
		t.Fatal(c, b)
	}
	if c, _, _ := do(t, "GET", uni+"config"+q, "", map[string]string{"If-None-Match": h.Get("ETag")}); c != 304 {
		t.Fatal(c)
	}
	if c, b, _ := do(t, "GET", s.URL+"/api/v2/server/config?token=tok&node_id=7&node_type=v2node", "", nil); c != 200 || !strings.Contains(b, `"protocol":"vless"`) || !strings.Contains(b, `"node_report_min_traffic":5`) {
		t.Fatal(c, b)
	}
	if c, b, _ := do(t, "GET", uni+"user"+q, "", nil); c != 200 || b != `{"users":[{"id":1,"uuid":"u-1","speed_limit":200,"device_limit":3},{"id":70000,"uuid":"u-2"}]}` {
		t.Fatal(c, b)
	}
	if c, b, h := do(t, "GET", uni+"user"+q, "", map[string]string{"X-Response-Format": "msgpack"}); c != 200 || h.Get("Content-Type") != "application/x-msgpack" || !strings.HasPrefix(b, "\x81\xa5users\xdd\x00\x00\x00\x02\x84\xa2id\x01") || !strings.Contains(b, "\xce\x00\x01\x11\x70") {
		t.Fatalf("%d %q", c, b)
	}
	if c, b, _ := do(t, "POST", uni+"push"+q, `{"1":[10,20],"2":[0,0]}`, nil); c != 200 || b != `{"data":true}` || r.calls["/v1/server/push"] != `{"traffic":[{"uid":1,"upload":10,"download":20}]}` {
		t.Fatal(c, b, r.calls)
	}
	for _, bad := range []string{`{"1":[-1,2]}`, `{"1":[1]}`, `nope`} {
		if c, _, _ := do(t, "POST", uni+"push"+q, bad, nil); c != 400 {
			t.Fatal(bad, c)
		}
	}
	if c, _, _ := do(t, "POST", uni+"push"+q, `[]`, nil); c != 200 {
		t.Fatal(c)
	}
	if c, _, _ := do(t, "POST", uni+"alive"+q, `{"1":["1.2.3.4_7","bad"],"x":["1.1.1.1"]}`, nil); c != 200 || r.calls["/v1/server/online"] != `{"users":[{"uid":1,"ip":"1.2.3.4"}]}` {
		t.Fatal(c, r.calls)
	}
	if c, b, _ := do(t, "GET", uni+"alivelist"+q, "", nil); c != 200 || strings.TrimSpace(b) != `{"alive":{"1":2}}` {
		t.Fatal(c, b)
	}
	if c, _, _ := do(t, "GET", uni+"push"+q, "", nil); c != 405 {
		t.Fatal(c)
	}
}
