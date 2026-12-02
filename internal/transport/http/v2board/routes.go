// Package v2board translates legacy clients' wire formats into native PPanel
// requests. All native authorization and business logic runs on the same router.
package v2board

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	dto "github.com/perfect-panel/backend/internal/module/billing/contract"

	"github.com/cloudwego/hertz/pkg/app"
	hertz "github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network"
)

// Manifest is committed with the migrated subscriptions, rather than rebuilt
// from legacy tables on every start. No plaintext node token is retained.
type Manifest struct {
	Timezone      string
	SubscribePath string
	TokenHash     string
	Nodes         map[string]NodeRef
	Settings      Settings
}

func (m *Manifest) Validate() error {
	if _, err := time.LoadLocation(m.Timezone); err != nil {
		return err
	}
	if m.TokenHash != "" {
		if digest, err := hex.DecodeString(m.TokenHash); err != nil || len(digest) != sha256.Size {
			return errors.New("invalid legacy node credential digest")
		}
	} else if len(m.Nodes) > 0 {
		return errors.New("legacy nodes require server_token in V2Board settings")
	}
	p := m.SubscribePath
	if len(p) < 2 || path.Clean(p) != p || p[0] != '/' || strings.ContainsAny(p, "?#%:*\\ \t\r\n") {
		return errors.New("invalid legacy subscription path")
	}
	if p == "/healthz" || p == "/readyz" || p == "/api/v2/server/config" {
		return fmt.Errorf("legacy subscription path %q is already registered", p)
	}
	if rt, ok := (&server{}).routes()[strings.TrimPrefix(p, "/api/v1/")]; ok && rt.method == http.MethodGet {
		return fmt.Errorf("legacy subscription path %q conflicts with a V2Board client route", p)
	}
	for _, action := range []string{"config", "user", "alivelist"} {
		if p == "/api/v1/server/UniProxy/"+action {
			return fmt.Errorf("legacy subscription path %q conflicts with a node route", p)
		}
	}
	return nil
}

type peerKey struct{}
type peer struct {
	conn    network.Conn
	headers http.Header
}

type nativeTransport struct{ router *hertz.Hertz }

func (t nativeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "ppanel.internal" || (!strings.HasPrefix(req.URL.Path, "/v1/") && !strings.HasPrefix(req.URL.Path, "/v2/server/")) {
		return nil, errors.New("invalid native PPanel route")
	}
	child := t.router.NewContext()
	src, _ := req.Context().Value(peerKey{}).(peer)
	child.SetConn(src.conn)
	child.Request.SetRequestURI(req.URL.RequestURI())
	child.Request.SetMethod(req.Method)
	child.Request.SetHost("ppanel.internal")
	for _, key := range []string{"User-Agent", "Content-Type", "Authorization", "Accept", "Idempotency-Key"} {
		if v := req.Header.Get(key); v != "" {
			child.Request.Header.Set(key, v)
		}
	}
	for _, key := range []string{"X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto"} {
		if v := src.headers.Get(key); v != "" {
			child.Request.Header.Set(key, v)
		}
	}
	if req.Body != nil {
		defer func() { _ = req.Body.Close() }()
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		child.Request.SetBody(b)
	}
	t.router.ServeHTTP(req.Context(), child)
	h := http.Header{}
	child.Response.Header.VisitAll(func(k, v []byte) { h.Add(string(k), string(v)) })
	return &http.Response{StatusCode: child.Response.StatusCode(), Header: h, Body: io.NopCloser(bytes.NewReader(child.Response.Body())), Request: req}, nil
}

type LegacyBilling interface {
	OwnOrderNumberByKey(context.Context, string) (string, error)
	LegacyCheckout(context.Context, *dto.V2CreateOrderRequest, string) (*dto.V2OrderResponse, error)
}

// Register installs only the method/path pairs that are actually supported.
// The native subscription handler owns the configured subscription URL.
func Register(router *hertz.Hertz, m *Manifest, nodeSecret func() string, auth func(context.Context, string) (context.Context, error), billing LegacyBilling, cache *redis.Client) {
	client := &http.Client{Transport: nativeTransport{router}, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loc, _ := time.LoadLocation(m.Timezone)
	s := &server{drafts: draftStore{cache}, billing: billing, authenticate: auth, upstream: "http://ppanel.internal", client: client, cfg: m.Settings, loc: loc, now: time.Now}
	wrap := func(handler http.Handler) app.HandlerFunc {
		return func(ctx context.Context, h *app.RequestContext) {
			u, err := url.ParseRequestURI(string(h.Request.Header.RequestURI()))
			if err != nil {
				h.AbortWithStatus(400)
				return
			}
			headers := make(http.Header)
			h.Request.Header.VisitAll(func(k, v []byte) { headers.Add(string(k), string(v)) })
			r := &http.Request{Method: string(h.Method()), URL: u, Header: headers, Host: string(h.Host()), Body: io.NopCloser(bytes.NewReader(h.Request.Body())), ContentLength: int64(len(h.Request.Body()))}
			// Buffer output in the Hertz response so outer middleware sees the final status and body size.
			w := &bufferedResponse{target: h, header: make(http.Header)}
			handler.ServeHTTP(w, r.WithContext(context.WithValue(ctx, peerKey{}, peer{h.GetConn(), headers})))
		}
	}
	handle := wrap(s.handler())
	for path, rt := range s.routes() {
		router.Handle(rt.method, "/api/v1/"+path, handle)
	}
	if m.TokenHash == "" {
		return
	}
	digest, _ := hex.DecodeString(m.TokenHash)
	n := &shim{tokenHash: [sha256.Size]byte(digest), secret: nodeSecret, upstream: "http://ppanel.internal", client: client, nodes: m.Nodes, beat: map[string]time.Time{}}
	nodes := wrap(n)
	for _, action := range []string{"config", "user", "alivelist"} {
		router.GET("/api/v1/server/UniProxy/"+action, nodes)
	}
	for _, action := range []string{"push", "alive"} {
		router.POST("/api/v1/server/UniProxy/"+action, nodes)
	}
	router.GET("/api/v2/server/config", nodes)
}

type bufferedResponse struct {
	target *app.RequestContext
	header http.Header
	sent   bool
}

func (w *bufferedResponse) Header() http.Header { return w.header }
func (w *bufferedResponse) WriteHeader(code int) {
	if w.sent {
		return
	}
	w.sent = true
	for k, values := range w.header {
		for _, v := range values {
			w.target.Response.Header.Add(k, v)
		}
	}
	w.target.SetStatusCode(code)
}
func (w *bufferedResponse) Write(b []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	w.target.Response.AppendBody(b)
	return len(b), nil
}
