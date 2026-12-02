package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/perfect-panel/backend/internal/module/network/contract"
	"github.com/perfect-panel/backend/internal/module/network/entity/node"
)

func TestLiveListenerAgents(t *testing.T) {
	for _, agent := range []string{"POLARIS", "PPANEL_NODE"} {
		t.Run(agent, func(t *testing.T) {
			runLiveListenerAgent(t, agent)
		})
	}
}
func runLiveListenerAgent(t *testing.T, agent string) {
	t.Helper()
	bin := os.Getenv("PPANEL_TEST_" + agent + "_BIN")
	if bin == "" {
		t.Skip("set PPANEL_TEST_" + agent + "_BIN to run the live node acceptance test")
	}
	f := newLTSFixture(t)
	ctx := t.Context()
	freePort := func() uint16 {
		t.Helper()
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer func() { _ = l.Close() }()
		return uint16(l.Addr().(*net.TCPAddr).Port)
	}
	update := func(rev int64, ps ...dto.Protocol) {
		t.Helper()
		if e := f.Network.UpdateServer(ctx, &dto.UpdateServerRequest{Id: f.server.Id, Name: f.server.Name, Address: f.server.Address, ListenerMode: true, ListenerRevision: rev, Protocols: ps}); e != nil {
			t.Fatal(e)
		}
	}
	get := func() []dto.Protocol {
		t.Helper()
		c, e := f.Network.QueryServerProtocolConfig(ctx, &dto.QueryServerConfigRequest{ServerID: f.server.Id, ListenerCapable: true})
		if e != nil {
			t.Fatal(e)
		}
		return c.Protocols
	}
	a := get()[0]
	a.Transport = "tcp"
	a.Security = "none"
	a.Port = freePort()
	update(0, a)
	a = get()[0]
	b := a
	b.ListenerID = ""
	b.Port = freePort()
	update(1, a, b)
	b = get()[1]
	entry := &node.Node{ServerId: f.server.Id, Name: "second", Address: "127.0.0.1", Port: b.Port, Protocol: "vless", ListenerID: b.ListenerID}
	f.create(entry)
	originalNodeID := mustNodeID(t, f.plan.Nodes)
	if e := f.DB.Model(f.plan).Update("nodes", f.plan.Nodes+","+strconv.FormatInt(entry.Id, 10)).Error; e != nil {
		t.Fatal(e)
	}
	domain := ""
	if agent == "PPANEL_NODE" {
		domain = mockListenerDestination(t, f)
	}
	panel, first, replayed, retire := listenerACKFixture(t, f, a.ListenerID)
	dir := t.TempDir()
	stop := launchListenerAgent(t, bin, panel.URL, f, dir)
	probe := newVLESSProbe(t, fmt.Sprintf("127.0.0.1:%d", a.Port))
	probe.targetDomain = domain
	probe.wait(f.sub.UUID, true)
	other := newVLESSProbe(t, fmt.Sprintf("127.0.0.1:%d", b.Port))
	other.targetDomain = domain
	other.wait(f.sub.UUID, true)
	select {
	case <-first:
	case <-time.After(12 * time.Second):
		t.Fatal("no accepted traffic on first listener")
	}
	if e := f.Network.DeleteNode(ctx, &dto.DeleteNodeRequest{Id: originalNodeID}); e != nil {
		t.Fatal(e)
	}
	update(2, b)
	probe.wait(f.sub.UUID, false)
	other.wait(f.sub.UUID, true)
	stop()
	if err := f.Network.DeleteNode(ctx, &dto.DeleteNodeRequest{Id: entry.Id}); err != nil {
		t.Fatal(err)
	}
	update(3)
	retire()
	launchListenerAgent(t, bin, panel.URL, f, dir)
	select {
	case <-replayed:
	case <-time.After(15 * time.Second):
		t.Fatal("retired listener batch was never retried")
	}
}

func listenerACKFixture(t *testing.T, f *ltsFixture, listener string) (*httptest.Server, chan struct{}, chan struct{}, func()) {
	t.Helper()
	var mu sync.Mutex
	var batch string
	var payload []byte
	var retired bool
	first, replayed := make(chan struct{}), make(chan struct{})
	var acknowledge sync.Once
	panel := f.livePanel(func(r *http.Request, body []byte) bool {
		if !strings.Contains(r.URL.Path, "/"+listener+"/") {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if batch == "" {
			batch = r.Header.Get("Idempotency-Key")
			if batch == "" {
				t.Error("empty batch ID")
				return false
			}
			payload = bytes.Clone(body)
			close(first)
		}
		if r.Header.Get("Idempotency-Key") == batch {
			if !bytes.Equal(body, payload) {
				t.Error("retry changed immutable batch")
			}
			if retired {
				acknowledge.Do(func() { close(replayed) })
				return false
			}
			return true
		}
		return false
	})
	return panel, first, replayed, func() { mu.Lock(); retired = true; mu.Unlock() }
}

func launchListenerAgent(t *testing.T, bin, url string, f *ltsFixture, dir string) func() {
	t.Helper()
	ctx := t.Context()
	file := filepath.Join(dir, "config.yml")
	cfg := fmt.Sprintf("Log:\n  Level: info\nApi:\n  ApiHost: %s\n  ServerID: %d\n  SecretKey: node-acceptance\n  Timeout: 3\n", url, f.server.Id)
	if e := os.WriteFile(file, []byte(cfg), 0600); e != nil {
		t.Fatal(e)
	}
	output := filepath.Join(dir, "agent.log")
	log, e := os.Create(output)
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, bin, "server", "--config", file)
	cmd.Dir = dir
	cmd.Stdout = log
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		_ = log.Close()
		t.Fatal(e)
	}
	stop := sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = log.Close()
		if t.Failed() {
			data, _ := os.ReadFile(output)
			if len(data) > 4800 {
				data = data[len(data)-4800:]
			}
			t.Logf("agent: %s", data)
		}
	})
	t.Cleanup(stop)
	return stop
}

func mustNodeID(t *testing.T, value string) int64 {
	t.Helper()
	id, e := strconv.ParseInt(value, 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	return id
}

// The Xray freedom outbound deliberately blocks direct loopback targets. This
// configured test outbound terminates CONNECT itself and echoes bytes locally.
func mockListenerDestination(t *testing.T, f *ltsFixture) string {
	const host = "listener-test.example"
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || !strings.HasPrefix(r.Host, host+":") {
			http.Error(w, "unknown fixture", 404)
			return
		}
		conn, rw, e := http.NewResponseController(w).Hijack()
		if e != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, e = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); e == nil {
			_, _ = io.Copy(conn, rw.Reader)
		}
	}))
	t.Cleanup(echo.Close)
	addr := echo.Listener.Addr().(*net.TCPAddr)
	data, e := json.Marshal([]dto.NodeOutbound{{Name: "test-echo", Protocol: "http", Address: "127.0.0.1", Port: int64(addr.Port), Rules: []string{"full:" + host}}})
	if e != nil {
		t.Fatal(e)
	}
	out := string(data)
	f.create(&node.ServerConfigOverride{ServerId: f.server.Id, Outbound: &out})
	return host
}
