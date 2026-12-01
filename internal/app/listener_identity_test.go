package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"google.golang.org/protobuf/proto"

	serverv1 "github.com/perfect-panel/backend/api/server/v1"
	"github.com/perfect-panel/backend/internal/config"
	"github.com/perfect-panel/backend/internal/transport/http/routes"

	"github.com/perfect-panel/backend/internal/module/network"
	dto "github.com/perfect-panel/backend/internal/module/network/contract"
	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"github.com/perfect-panel/backend/internal/module/network/entity/traffic"
	"github.com/perfect-panel/backend/internal/module/platform/entity/inbox"
)

// In the same server and subscription: activate a legacy listener, replace it
// by another VLESS, then submit both an uncertain retry and a late first send.
func TestListenerTailSettlement(t *testing.T) {
	for _, driver := range []string{"POSTGRES", "MYSQL", "MARIADB"} {
		t.Run(driver, func(t *testing.T) {
			testListenerTailSettlement(t, newLTSFixtureFor(t, "PPANEL_LTS_TEST_"+driver+"_DSN"))
		})
	}
}
func testListenerTailSettlement(t *testing.T, f *ltsFixture) {
	ctx := t.Context()
	config := func() *dto.QueryServerConfigResponse {
		r, err := f.Network.QueryServerProtocolConfig(ctx, &dto.QueryServerConfigRequest{ServerID: f.server.Id, ListenerCapable: true})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	edit := func(revision int64, ps ...dto.Protocol) error {
		return f.Network.UpdateServer(ctx, &dto.UpdateServerRequest{Id: f.server.Id, Name: f.server.Name, Address: f.server.Address, ListenerMode: true, ListenerRevision: revision, Protocols: ps})
	}
	old := config().Protocols[0]
	legacy := dto.ServerPushUserTrafficRequest{ServerCommon: f.scope(), ReportID: "before-upgrade", Traffic: []dto.UserTraffic{{SID: f.sub.Id, Upload: 3}}}
	if err := f.Network.ServerPushUserTraffic(ctx, &legacy); err != nil {
		t.Fatal(err)
	}
	if err := edit(0, old); err != nil {
		t.Fatal(err)
	}
	first := config().Protocols[0]
	if first.ListenerID == "" || first.CertificateSlot != "vless" {
		t.Fatal("legacy listener lost identity or certificate slot")
	}
	if _, err := f.Network.QueryServerProtocolConfig(ctx, &dto.QueryServerConfigRequest{ServerID: f.server.Id}); !errors.Is(err, node.ErrListenerConflict) {
		t.Fatalf("old agent received ambiguous config: %v", err)
	}
	second := first
	second.ListenerID = ""
	second.Transport = "xhttp"
	second.Path = "/x"
	second.Ratio = 2
	if err := edit(1, first, second); err != nil {
		t.Fatal(err)
	}
	second = config().Protocols[1]
	if first.ListenerID == second.ListenerID {
		t.Fatal("listener identities collide")
	}
	revision := int64(2)
	scope := func(id string) dto.ServerCommon {
		return dto.ServerCommon{ConfigRevision: revision, ServerId: f.server.Id, Protocol: "vless", ListenerID: id}
	}
	pull := func(id string) []dto.ServerUser {
		r, _, err := f.Network.GetServerUserList(ctx, &dto.GetServerUserListRequest{ServerCommon: scope(id)}, network.RequestMeta{})
		if err != nil {
			t.Fatal(err)
		}
		return r.Users
	}
	if got := pull(first.ListenerID); len(got) != 1 || got[0].Id != f.sub.Id || got[0].UUID != f.sub.UUID {
		t.Fatal("old node binding lost")
	}
	for _, u := range pull(second.ListenerID) {
		if u.UUID == f.sub.UUID {
			t.Fatal("unbound listener received sibling credential")
		}
	}
	push := func(listener, batch string, bytes int64) error {
		origin := scope(listener)
		if listener == first.ListenerID {
			origin.ConfigRevision = 2
		} else if listener == second.ListenerID && revision > 2 {
			origin.ConfigRevision = 3
		}
		return f.Network.ServerPushUserTraffic(ctx, &dto.ServerPushUserTrafficRequest{ServerCommon: origin, ReportID: batch, Traffic: []dto.UserTraffic{{SID: f.sub.Id, Upload: bytes}}})
	}
	checkListenerWire(t, f, first.ListenerID, revision)
	if err := push(first.ListenerID, legacy.ReportID, 3); err != nil {
		t.Fatal(err)
	}
	if err := push(first.ListenerID, "lost-ack", 5); err != nil {
		t.Fatal(err)
	}
	if err := edit(2, second); err == nil {
		t.Fatal("deleted referenced listener")
	}
	var entry node.Node
	if err := f.DB.Where("server_id = ?", f.server.Id).First(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.Network.UpdateNode(ctx, &dto.UpdateNodeRequest{Id: entry.Id, Name: entry.Name, Address: entry.Address, Port: entry.Port, ServerId: entry.ServerId, ListenerID: second.ListenerID, Protocol: second.Type}); err != nil {
		t.Fatal(err)
	}
	if err := edit(2, second); err != nil {
		t.Fatal(err)
	}
	revision = 3
	if got := pull(second.ListenerID); len(got) != 1 || got[0].UUID != f.sub.UUID {
		t.Fatal("new binding lost")
	}
	if _, err := f.Network.ResolveListener(ctx, scope(first.ListenerID), false); !errors.Is(err, node.ErrListenerMissing) {
		t.Fatal("retired listener admitted new users", err)
	}
	second.Ratio = 9 // the queued report from revision 3 must still use 2x
	replacement := old
	replacement.Ratio = 3
	if err := edit(3, second, replacement); err != nil {
		t.Fatal(err)
	}
	revision = 4
	replacement = config().Protocols[1]
	if replacement.ListenerID == first.ListenerID || replacement.ListenerID == second.ListenerID {
		t.Fatal("new listener reused an ID")
	}
	if err := f.Network.UpdateNode(ctx, &dto.UpdateNodeRequest{Id: entry.Id, Name: entry.Name, Address: entry.Address, Port: entry.Port, ServerId: entry.ServerId, ListenerID: replacement.ListenerID, Protocol: replacement.Type}); err != nil {
		t.Fatal(err)
	}
	if got := pull(replacement.ListenerID); len(got) != 1 || got[0].UUID != f.sub.UUID {
		t.Fatal("replacement lost entitlement")
	}
	assertListenerBilling(t, f, first.ListenerID, second.ListenerID, replacement.ListenerID, push)
}

func assertListenerBilling(t *testing.T, f *ltsFixture, first, second, replacement string, push func(string, string, int64) error) {
	t.Helper()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for _, r := range []struct {
				id, batch string
				bytes     int64
			}{{first, "lost-ack", 5}, {first, "tail", 7}, {second, "tail", 11}, {replacement, "tail", 13}} {
				if err := push(r.id, r.batch, r.bytes); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if err := push(first, "tail", 9); !errors.Is(err, inbox.ErrTrafficReportConflict) {
		t.Fatal("receipt digest mismatch accepted", err)
	}
	ctx := t.Context()
	flush := network.NewTrafficAggregator(f.taskDependencies(nil).Traffic.Aggregator)
	for range 2 {
		if err := flush.FlushDueBuckets(ctx, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	const want = 3 + 5 + 7 + 11*2 + 13*3
	if used := f.reloadSub().Upload; used != want {
		t.Fatalf("subscription was billed %d, want %d", used, want)
	}
	var logs []traffic.TrafficLog
	if err := f.DB.Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, l := range logs {
		if l.ServerId != f.server.Id || l.SubscribeId != f.sub.Id {
			t.Fatal("wrong traffic owner")
		}
		total += l.Upload
	}
	if total != want {
		t.Fatalf("server traffic %d, want %d", total, want)
	}
	ranks, err := f.Store.TrafficLog().QueryServerTrafficRanking(ctx, time.Now().Add(-24*time.Hour), time.Now().Add(24*time.Hour))
	if err != nil || len(ranks) != 1 || ranks[0].ServerId != f.server.Id || ranks[0].Total != want {
		t.Fatalf("server ranking: %+v, %v", ranks, err)
	}

}

// Exercise the actual Hertz groups (including path identity, secret middleware,
// representation negotiation and receipt ACK), not only the application facade.
func checkListenerWire(t *testing.T, f *ltsFixture, id string, rev int64) {
	t.Helper()
	engine := server.New(server.WithDisablePrintRoute(true))
	var c config.Config
	c.Node.NodeSecret = "node-acceptance"
	routes.RegisterHandlers(engine, routes.Dependencies{Config: c, Network: f.Network})
	serverPath := fmt.Sprintf("/v2/server/%d", f.server.Id)
	path := serverPath + "/listeners/" + id
	secret := "?secret_key=node-acceptance"
	auth := ut.Header{Key: "X-PPanel-Listener-Revision", Value: strconv.FormatInt(rev, 10)}
	run := func(method, url string, body string, headers ...ut.Header) *ut.ResponseRecorder {
		var payload *ut.Body
		if body != "" {
			payload = &ut.Body{Body: strings.NewReader(body), Len: len(body)}
			headers = append(headers, ut.Header{Key: "Content-Type", Value: "application/json"})
		}
		return ut.PerformRequest(engine.Engine, method, url, payload, headers...)
	}
	if r := run("GET", serverPath+secret, ""); r.Code != 409 {
		t.Fatalf("legacy config %d", r.Code)
	}
	response := run("GET", serverPath+secret, "", ut.Header{Key: "X-PPanel-Capabilities", Value: "listener-id-v1"}, ut.Header{Key: "Accept", Value: "application/protobuf"})
	var configReply serverv1.QueryServerProtocolConfigResponse
	if response.Code != 200 || proto.Unmarshal(response.Body.Bytes(), &configReply) != nil || configReply.GetData().GetListenerRevision() != rev || configReply.GetData().GetProtocols()[0].GetListenerId() != id {
		t.Fatal("negotiated protobuf omitted listener identity")
	}
	if r := run("GET", path+"/users"+secret+"&server_id=999999", "", auth); r.Code != 200 || !strings.Contains(r.Body.String(), f.sub.UUID) {
		t.Fatal("listener users", r.Code, r.Body.String())
	}
	if r := run("GET", path+"/users"+secret+"&protocol=trojan", "", auth); r.Code != 400 {
		t.Fatal("type mismatch", r.Code)
	}
	if r := run("GET", path+"/users", "", auth); r.Code != 403 {
		t.Fatal("missing secret", r.Code)
	}
	if r := run("GET", "/v1/server/user"+secret+"&protocol=vless&server_id="+strconv.FormatInt(f.server.Id, 10), ""); r.Code != 409 {
		t.Fatal("legacy data path", r.Code)
	}
	// A zero-delta batch tests the ACK wire format without changing the totals.
	r := run("POST", path+"/traffic"+secret, fmt.Sprintf(`{"traffic":[{"uid":%d,"upload":0,"download":0}]}`, f.sub.Id), auth, ut.Header{Key: "Idempotency-Key", Value: "wire-ack"})
	if r.Code != 200 || r.Header().Get("Idempotency-Key") != "wire-ack" {
		t.Fatalf("missing durable ACK: %d %s", r.Code, r.Body.String())
	}
}
