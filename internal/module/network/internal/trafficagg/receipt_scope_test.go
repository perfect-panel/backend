package trafficagg

import (
	"context"
	"testing"
	"time"

	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"github.com/perfect-panel/backend/internal/module/platform/entity/inbox"
)

type existingReceipt struct {
	ReportStore
	key, digest string
}

func (s existingReceipt) CheckTrafficReceipt(_ context.Context, key, digest string) (bool, error) {
	if key != s.key {
		return false, nil
	}
	if digest != s.digest {
		return false, inbox.ErrTrafficReportConflict
	}
	return true, nil
}

func TestMigratedListenerFindsHistoricalProtocolSpelling(t *testing.T) {
	const server = 7
	for _, pair := range [][2]string{{"hysteria", "hysteria2"}, {"shadowsocksr", "ssr"}, {"shadowsocksr", "shadowsocks-r"}} {
		batch := []UserTraffic{{SID: 1, Upload: 10}}
		old, err := newReceipt(server, pair[1], "tail", batch, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		a := New(Deps{Reports: existingReceipt{key: old.Key, digest: old.Digest}})
		for _, scope := range []string{pair[0], "de298041-da57-4242-a32b-bd45da2b3838"} {
			r, err := newReceipt(server, scope, "tail", batch, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			known, err := a.knownReceipt(t.Context(), r, server, scope, "tail")
			if err != nil || known != (scope == pair[0]) {
				t.Fatalf("checking %s against %s: %t %v", scope, pair[1], known, err)
			}
		}
	}
}

func TestLegacyAliasUsesStoredRate(t *testing.T) {
	server := &node.Server{Protocols: `[{"type":"hysteria","ratio":2}]`}
	rate, found, err := protocolRatio(server, "hysteria2")
	if err != nil || !found || rate != 2 {
		t.Fatalf("legacy alias rate: %v %v %v", rate, found, err)
	}
}
