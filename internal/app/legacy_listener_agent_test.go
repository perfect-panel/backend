package app

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/perfect-panel/backend/internal/module/network/entity/node"
)

// Set the binary to a build predating listener IDs. This exercises the untouched
// node, its protobuf negotiation and the original v1 accounting endpoint.
func TestLiveLegacyListenerAgent(t *testing.T) {
	bin := os.Getenv("PPANEL_TEST_LEGACY_NODE_BIN")
	if bin == "" {
		t.Skip("set PPANEL_TEST_LEGACY_NODE_BIN to exercise an unmodified node")
	}
	f := newLTSFixture(t)
	reserve, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := reserve.Addr().(*net.TCPAddr).Port
	if e = reserve.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.server.MarshalProtocols([]node.Protocol{{Type: "vless", Port: uint16(port), Transport: "tcp", Enable: true, Ratio: 1}}); e != nil {
		t.Fatal(e)
	}
	if e = f.DB.Model(f.server).UpdateColumn("protocols", f.server.Protocols).Error; e != nil {
		t.Fatal(e)
	}
	domain := mockListenerDestination(t, f)
	acknowledged := make(chan struct{})
	var once sync.Once
	panel := f.livePanel(func(r *http.Request, _ []byte) bool {
		if r.URL.Path == "/v1/server/push" && r.URL.Query().Get("protocol") == "vless" && r.Header.Get("Idempotency-Key") != "" {
			once.Do(func() { close(acknowledged) })
		}
		return false
	})
	launchListenerAgent(t, bin, panel.URL, f, t.TempDir())
	probe := newVLESSProbe(t, fmt.Sprintf("127.0.0.1:%d", port))
	probe.targetDomain = domain
	probe.wait(f.sub.UUID, true)
	select {
	case <-acknowledged:
	case <-time.After(12 * time.Second):
		t.Fatal("legacy traffic was not acknowledged")
	}
}
