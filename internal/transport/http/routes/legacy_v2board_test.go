package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/perfect-panel/backend/internal/config"
	"github.com/perfect-panel/backend/internal/module/subscription"
	dto "github.com/perfect-panel/backend/internal/module/subscription/contract"
	old "github.com/perfect-panel/backend/internal/transport/http/v2board"
)

type oldSubscription struct {
	subscription.Service
	token string
}

func (s *oldSubscription) Deliver(_ context.Context, _ subscription.RequestMeta, r *dto.SubscribeRequest) (*dto.SubscribeResponse, error) {
	s.token = r.Token
	return &dto.SubscribeResponse{Config: []byte("imported nodes")}, nil
}

func TestLegacySubscriptionLinks(t *testing.T) {
	const path = "/api/v1/client/subscribe"
	const token = "0123456789abcdef0123456789abcdef"
	for _, current := range []string{path, "/subscriptions/new"} {
		var cfg config.Config
		cfg.Subscribe.SubscribePath = current
		cfg.Subscribe.PanDomain = true
		service := &oldSubscription{}
		router := server.New()
		RegisterHandlers(router, Dependencies{Config: cfg, Subscription: service, LegacyV2Board: &old.Manifest{Timezone: "UTC", SubscribePath: path, Settings: old.Settings{Guest: old.M{"app_name": "Example"}}}})
		w := ut.PerformRequest(router.Engine, "GET", path+"?token="+token, nil, ut.Header{Key: "Host", Value: "old.example"})
		if w.Code != 200 || w.Body.String() != "imported nodes" || service.token != token {
			t.Fatalf("old URL: %d %q", w.Code, w.Body.String())
		}
		w = ut.PerformRequest(router.Engine, "GET", "/api/v1/guest/comm/config", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Example") {
			t.Fatal("legacy settings missing")
		}
		w = ut.PerformRequest(router.Engine, "GET", "/api/v1/user/info", nil)
		if w.Code != 403 {
			t.Fatalf("unauthenticated legacy request returned %d", w.Code)
		}
	}
	aliasRouter := server.New()
	service := &oldSubscription{}
	RegisterHandlers(aliasRouter, Dependencies{Subscription: service, LegacyV2Board: &old.Manifest{Timezone: "UTC", SubscribePath: "/mysub"}})
	for _, p := range []string{"/mysub", path, "/v1/subscribe/config"} {
		if w := ut.PerformRequest(aliasRouter.Engine, "GET", p+"?token="+token, nil); w.Code != 200 || w.Body.String() != "imported nodes" {
			t.Fatalf("missing subscription alias %s", p)
		}
	}
	router := server.New()
	RegisterHandlers(router, Dependencies{})
	if w := ut.PerformRequest(router.Engine, "GET", "/api/v1/guest/comm/config", nil); w.Code != 404 {
		t.Fatalf("legacy route enabled by default: %d", w.Code)
	}
}

func TestLegacyDispatchUsesNativeCredentialsAndNodeMapping(t *testing.T) {
	router := server.New()
	router.GET("/v1/public/user/subscribe", func(_ context.Context, c *app.RequestContext) {
		if string(c.GetHeader("Authorization")) != "native-session" {
			t.Error("lost authenticated user")
		}
		c.JSON(200, map[string]any{"code": 200, "data": map[string]any{"list": []map[string]any{{"id": 9, "token": "old-token", "status": 1}}}})
	})
	router.POST("/v1/auth/login", func(_ context.Context, c *app.RequestContext) {
		var body map[string]string
		if json.Unmarshal(c.Request.Body(), &body) != nil || body["email"] != "user@example.test" {
			t.Error("incorrect native login")
		}
		c.JSON(200, map[string]any{"code": 200, "data": map[string]string{"token": "native-session"}})
	})
	router.GET("/v1/server/alivelist", func(_ context.Context, c *app.RequestContext) {
		if c.Query("secret_key") != "native-node-secret" || c.Query("server_id") != "27" {
			t.Error("incorrect native node scope")
		}
		c.JSON(200, map[string]any{"code": 200, "data": map[string]any{"alive": map[string]int{"1": 2}}})
	})
	sum := sha256.Sum256([]byte("old-node"))
	old.Register(router, &old.Manifest{Timezone: "UTC", TokenHash: hex.EncodeToString(sum[:]), Nodes: map[string]old.NodeRef{"vless:7": {Server: 27, Protocol: "vless"}}}, func() string { return "native-node-secret" }, func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }, nil, nil)
	body := "email=user%40example.test&password=secret12"
	w := ut.PerformRequest(router.Engine, "POST", "/api/v1/passport/auth/login", &ut.Body{Body: strings.NewReader(body), Len: len(body)}, ut.Header{Key: "Content-Type", Value: "application/x-www-form-urlencoded"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"auth_data":"native-session"`) || !strings.Contains(w.Body.String(), `"token":"old-token"`) {
		t.Fatalf("legacy login: %d %s", w.Code, w.Body.String())
	}
	path := "/api/v1/server/UniProxy/alivelist?node_type=vless&node_id=7&token="
	w = ut.PerformRequest(router.Engine, "GET", path+"old-node", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"1":2`) {
		t.Fatalf("legacy node: %d %s", w.Code, w.Body.String())
	}
	for _, invalid := range []string{path + "bad", strings.Replace(path, "node_id=7", "node_id=27", 1) + "old-node"} {
		if res := ut.PerformRequest(router.Engine, "GET", invalid, nil); res.Code == 200 {
			t.Fatal("accepted an invalid node credential or unmapped node")
		}
	}
}

func TestCustomLegacySubscriptionPath(t *testing.T) {
	for _, p := range []string{"/api/v1/client/subscribe", "/old/sub", "/v1/site-sub", "/v1/subscribe/config"} {
		if err := ValidateLegacyPath(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"/v1/public/user/info", "/v1/notify/PayPal/token", "/v2/server/14"} {
		if err := ValidateLegacyPath(p); err == nil {
			t.Fatalf("accepted colliding path %s", p)
		}
	}
}
