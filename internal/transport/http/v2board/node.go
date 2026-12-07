package v2board

// The node half: nodes that speak v2board's node API (UniProxy and
// /api/v2/server/config) work against PPanel unchanged.

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // G505: V2Board wire compatibility
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBody      = 8 << 20
	mbps         = 1 << 20 // PPanel stores speed limits in 1048576 bit/s units
	maxOnline    = 10000   // PPanel refuses larger online reports
	heartbeatGap = 55 * time.Second
)

var errNoServer = errors.New("server is not exist")

type shim struct {
	tokenHash [sha256.Size]byte
	upstream  string
	secret    func() string // current PPanel NodeSecret
	client    *http.Client
	nodes     map[string]NodeRef // "vmess:3"

	mu   sync.Mutex
	beat map[string]time.Time
}

type protocol struct {
	Type              string  `json:"type"`
	Port              uint16  `json:"port"`
	Enable            bool    `json:"enable"`
	Security          string  `json:"security"`
	SNI               string  `json:"sni"`
	Transport         string  `json:"transport"`
	Host              string  `json:"host"`
	Path              string  `json:"path"`
	ServiceName       string  `json:"service_name"`
	Flow              string  `json:"flow"`
	AllowInsecure     bool    `json:"allow_insecure"`
	CertMode          string  `json:"cert_mode"`
	CertDNSProvider   string  `json:"cert_dns_provider"`
	CertDNSEnv        string  `json:"cert_dns_env"`
	AcceptProxy       bool    `json:"accept_proxy_protocol"`
	XhttpMode         string  `json:"xhttp_mode"`
	XhttpExtra        string  `json:"xhttp_extra"`
	Cipher            string  `json:"cipher"`
	ServerKey         string  `json:"server_key"`
	Plugin            string  `json:"plugin"`
	PluginOptions     M       `json:"plugin_opts"`
	ReduceRtt         bool    `json:"reduce_rtt"`
	CongestionControl string  `json:"congestion_controller"`
	PaddingScheme     string  `json:"padding_scheme"`
	UpMbps            int64   `json:"up_mbps"`
	DownMbps          int64   `json:"down_mbps"`
	Obfs              string  `json:"obfs"`
	ObfsPassword      string  `json:"obfs_password"`
	RealityServerAddr string  `json:"reality_server_addr"`
	RealityServerPort int     `json:"reality_server_port"`
	RealityPrivateKey string  `json:"reality_private_key"`
	RealityPublicKey  string  `json:"reality_public_key"`
	RealityShortID    string  `json:"reality_short_id"`
	Encryption        string  `json:"encryption"`
	Ratio             float64 `json:"ratio"`
}

type serverConfig struct {
	TrafficReportThreshold int64      `json:"traffic_report_threshold"`
	PushInterval           int64      `json:"push_interval"`
	PullInterval           int64      `json:"pull_interval"`
	Protocols              []protocol `json:"protocols"`
}

// call sends one request upstream. The secret travels in the query string, so
// errors must never carry the URL.
func (s *shim) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	secret := s.secret()
	if secret == "" {
		return errors.New("native node credentials unavailable")
	}
	q.Set("secret_key", secret)
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.upstream+path+"?"+q.Encode(), rd)
	if err != nil {
		return errors.New("build upstream request")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL
		}
		return fmt.Errorf("upstream %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("upstream %s: read: %w", path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return errNoServer
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream %s: status %d", path, resp.StatusCode)
	}
	// Reports answer HTTP 200 with an error code in the body.
	var env struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &env) == nil && env.Code != nil {
		if *env.Code != 200 && *env.Code != 0 {
			return fmt.Errorf("upstream %s: code %d", path, *env.Code)
		}
		if len(env.Data) > 0 && string(env.Data) != "null" {
			b = env.Data
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("upstream %s: decode", path)
	}
	return nil
}

// NodeRef is the PPanel server and protocol behind a v2board node.
type NodeRef struct {
	Server   int64  `json:"server"`
	Protocol string `json:"protocol"`
}

// nodeType is the canonical v2board node type; "" is one this program does
// not know.
func nodeType(t string) string {
	switch t {
	case "v2ray":
		return "vmess"
	case "hysteria2":
		return "hysteria"
	case "vless", "vmess", "trojan", "shadowsocks", "hysteria", "tuic", "anytls", "v2node":
		return t
	}
	return ""
}

// resolve finds the server behind a node. One that was not migrated is taken
// to be a server made in PPanel since, unless its number belongs to another
// node's server.
func (s *shim) resolve(typ string, id int64) (NodeRef, error) {
	if r, ok := s.nodes[typ+":"+strconv.FormatInt(id, 10)]; ok {
		return r, nil
	}
	return NodeRef{}, errNoServer
}

func (s *shim) fetchConfig(ctx context.Context, n *NodeRef) (*serverConfig, *protocol, error) {
	var c serverConfig
	q := url.Values{}
	if n.Protocol != "" {
		q.Set("protocols", n.Protocol)
	}
	if err := s.call(ctx, http.MethodGet, "/v2/server/"+strconv.FormatInt(n.Server, 10), q, nil, &c); err != nil {
		return nil, nil, err
	}
	for i := range c.Protocols {
		if p := &c.Protocols[i]; p.Enable && (n.Protocol == "" || p.Type == n.Protocol) {
			n.Protocol = p.Type
			return &c, p, nil
		}
	}
	return nil, nil, errNoServer
}

func nilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func tlsOf(p *protocol) (mode int, settings any, err error) {
	switch p.Security {
	case "", "none":
		return 0, nil, nil
	case "tls":
		m := map[string]any{"server_name": p.SNI}
		if p.AllowInsecure {
			m["allow_insecure"] = "1"
		}
		return 1, m, nil
	case "reality":
		port := p.RealityServerPort
		if port == 0 {
			port = 443
		}
		return 2, map[string]any{
			"server_name": p.SNI, "dest": p.RealityServerAddr, "server_port": strconv.Itoa(port),
			"private_key": p.RealityPrivateKey, "public_key": p.RealityPublicKey, "short_id": p.RealityShortID,
		}, nil
	}
	return 0, nil, fmt.Errorf("unsupported security %q", p.Security)
}

func transportOf(p *protocol) (string, any, error) {
	var network string
	var st map[string]any
	switch p.Transport {
	case "", "tcp":
		network = "tcp"
	case "ws":
		network, st = "ws", map[string]any{"path": p.Path}
		if p.Host != "" {
			st["headers"] = map[string]any{"Host": p.Host}
		}
	case "httpupgrade", "xhttp":
		network, st = p.Transport, map[string]any{"path": p.Path, "host": p.Host}
		if p.XhttpMode != "" {
			st["mode"] = p.XhttpMode
		}
		if p.XhttpExtra != "" {
			var extra any
			if err := json.Unmarshal([]byte(p.XhttpExtra), &extra); err != nil {
				return "", nil, errors.New("xhttp extra is not JSON")
			}
			st["extra"] = extra
		}
	case "grpc":
		network, st = "grpc", map[string]any{"serviceName": p.ServiceName}
	default:
		return "", nil, fmt.Errorf("unsupported transport %q", p.Transport)
	}
	if p.AcceptProxy {
		if st == nil {
			st = map[string]any{}
		}
		st["acceptProxyProtocol"] = true
	}
	if st == nil {
		return network, nil, nil // a nil map in an interface would not be null
	}
	return network, st, nil
}

func padding(p *protocol) any {
	if p.PaddingScheme == "" {
		return nil
	}
	return strings.Split(p.PaddingScheme, "\n")
}

// serverKey is v2board's SS2022 server key: PPanel stores the text it encodes.
func serverKey(p *protocol) (string, bool) {
	if !strings.HasPrefix(p.Cipher, "2022-") {
		return "", false
	}
	return base64.StdEncoding.EncodeToString([]byte(p.ServerKey)), true
}

func obfsHost(p *protocol) (string, error) {
	if p.Plugin != "obfs" || p.PluginOptions["mode"] != "http" {
		return "", fmt.Errorf("unsupported shadowsocks plugin %q", p.Plugin)
	}
	h, _ := p.PluginOptions["host"].(string)
	return h, nil
}

// buildConfig renders v2board's answer; v2 selects /api/v2/server/config's shape.
func buildConfig(c *serverConfig, p *protocol, v2 bool) (map[string]any, error) {
	if p.Encryption != "" && p.Encryption != "none" {
		return nil, errors.New("vless encryption is not supported")
	}
	mode, tls, err := tlsOf(p)
	if err != nil {
		return nil, err
	}
	base := map[string]any{"push_interval": c.PushInterval, "pull_interval": c.PullInterval}
	out := map[string]any{"server_port": p.Port, "base_config": base}
	if v2 {
		base["node_report_min_traffic"], base["device_online_min_traffic"] = c.TrafficReportThreshold, 0
		return out, buildV2(out, p, mode, tls)
	}
	switch p.Type {
	case "vless":
		network, settings, err := transportOf(p)
		if err != nil {
			return nil, err
		}
		out["network"], out["networkSettings"], out["tls"], out["flow"], out["tls_settings"] = network, settings, mode, nilIfEmpty(p.Flow), tls
		out["encryption"], out["encryption_settings"] = nil, nil
	case "vmess", "trojan":
		network, settings, err := transportOf(p)
		if err != nil {
			return nil, err
		}
		if mode == 2 {
			return nil, fmt.Errorf("%s with REALITY is not in v2board's node API", p.Type)
		}
		out["network"], out["networkSettings"] = network, settings
		if p.Type == "vmess" {
			out["tls"] = mode
		} else {
			out["host"], out["server_name"] = p.SNI, p.SNI
		}
	case "shadowsocks":
		out["cipher"], out["obfs"], out["obfs_settings"] = p.Cipher, nil, nil
		if p.Plugin != "" {
			h, err := obfsHost(p)
			if err != nil {
				return nil, err
			}
			out["obfs"], out["obfs_settings"] = "http", map[string]any{"host": h, "path": "/"}
		}
		if k, ok := serverKey(p); ok {
			out["server_key"] = k
		}
	case "tuic":
		out["server_name"], out["congestion_control"], out["zero_rtt_handshake"] = p.SNI, p.CongestionControl, p.ReduceRtt
	case "hysteria":
		out["version"], out["host"], out["server_name"] = 2, p.SNI, p.SNI
		out["up_mbps"], out["down_mbps"], out["ignore_client_bandwidth"] = p.UpMbps, p.DownMbps, p.UpMbps == 0 && p.DownMbps == 0
		out["obfs"], out["obfs-password"] = nilIfEmpty(p.Obfs), nilIfEmpty(p.ObfsPassword)
	case "anytls":
		out["server_name"], out["padding_scheme"] = p.SNI, padding(p)
	default:
		return nil, fmt.Errorf("unsupported protocol %q", p.Type)
	}
	return out, nil
}

// @Summary Get the V2Node configuration
// @Description Uses the v2node mapping for node_id and returns the V2Node layout with protocol and network_settings.
// @Tags v2board
// @Produce json
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param If-None-Match header string false "ETag from a previous response in the same format"
// @Success 200 {object} v2board.V2NodeConfig
// @Success 304 "Unchanged, no response body"
// @Header 200,304 {string} ETag "Cache validator for this representation"
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v2/server/config [get]
func buildV2(out map[string]any, p *protocol, mode int, tls any) error {
	if st, ok := tls.(map[string]any); ok {
		// v2board always sends these to v2node; REALITY ignores them.
		st["cert_mode"], st["reject_unknown_sni"] = "self", "0"
		if _, ok := st["allow_insecure"]; !ok {
			st["allow_insecure"] = "0"
		}
		if mode == 1 && p.CertMode != "" {
			st["cert_mode"] = p.CertMode
			if p.CertMode == "dns" {
				st["provider"], st["dns_env"] = p.CertDNSProvider, p.CertDNSEnv
			}
		}
	}
	for k, v := range map[string]any{
		"listen_ip": "0.0.0.0", "protocol": p.Type, "network": "tcp", "network_settings": nil, "tls": mode, "tls_settings": tls, "flow": nil,
		"encryption": nil, "encryption_settings": nil, "cipher": nil, "congestion_control": nil, "zero_rtt_handshake": false, "up_mbps": p.UpMbps, "down_mbps": p.DownMbps,
		"obfs": nil, "obfs_password": nil, "padding_scheme": nil, "ignore_client_bandwidth": p.UpMbps == 0 && p.DownMbps == 0,
	} {
		out[k] = v
	}
	switch p.Type {
	case "vless", "vmess", "trojan":
		network, settings, err := transportOf(p)
		if err != nil {
			return err
		}
		out["network"], out["network_settings"], out["flow"] = network, settings, nilIfEmpty(p.Flow)
	case "shadowsocks":
		out["cipher"] = p.Cipher
		if p.Plugin != "" {
			h, err := obfsHost(p)
			if err != nil {
				return err
			}
			out["network"], out["network_settings"] = "http", map[string]any{"Host": h, "path": "/"}
		}
		if k, ok := serverKey(p); ok {
			out["server_key"] = k
		}
	case "tuic":
		out["congestion_control"], out["zero_rtt_handshake"] = nilIfEmpty(p.CongestionControl), p.ReduceRtt
	case "hysteria":
		out["protocol"], out["obfs"], out["obfs_password"] = "hysteria2", nilIfEmpty(p.Obfs), nilIfEmpty(p.ObfsPassword)
	case "anytls":
		out["padding_scheme"] = padding(p)
	default:
		return fmt.Errorf("unsupported protocol %q", p.Type)
	}
	return nil
}

type user struct {
	ID          int64  `json:"id"`
	UUID        string `json:"uuid"`
	SpeedLimit  int64  `json:"speed_limit,omitempty"`
	DeviceLimit int64  `json:"device_limit,omitempty"`
}

func convertUsers(in []user) []user {
	out := make([]user, len(in))
	for i, u := range in {
		out[i] = u
		if u.SpeedLimit > 0 {
			out[i].SpeedLimit = max((u.SpeedLimit+mbps/2)/mbps, 1) // a limit must not round down to "unlimited"
		}
	}
	return out
}

func (n NodeRef) scope() url.Values {
	return url.Values{"protocol": {n.Protocol}, "server_id": {strconv.FormatInt(n.Server, 10)}}
}

func (n NodeRef) String() string { return n.Protocol + "/" + strconv.FormatInt(n.Server, 10) }

// heartbeat keeps the server "online" in PPanel; these nodes report no load
// figures, so they are zero.
func (s *shim) heartbeat(ctx context.Context, n NodeRef) {
	id := n.String()
	now := time.Now()
	s.mu.Lock()
	due := now.Sub(s.beat[id]) >= heartbeatGap
	if due {
		s.beat[id] = now
	}
	s.mu.Unlock()
	if !due {
		return
	}
	{
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		body := map[string]any{"cpu": 0, "mem": 0, "disk": 0, "updated_at": now.UnixMilli()}
		if err := s.call(ctx, http.MethodPost, "/v1/server/status", n.scope(), body, nil); err != nil {
			log.Printf("heartbeat server=%s: %v", id, err)
		}
	}
}

func writeMessage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (s *shim) fail(w http.ResponseWriter, n NodeRef, err error) {
	if errors.Is(err, errNoServer) {
		writeMessage(w, http.StatusInternalServerError, errNoServer.Error()) // as v2board
		return
	}
	log.Printf("legacy node %d: native request failed", n.Server)
	writeMessage(w, http.StatusBadGateway, "upstream error")
}

func writeTagged(w http.ResponseWriter, r *http.Request, body []byte, ctype string) {
	sum := sha1.Sum(body) //nolint:gosec // G401: legacy HTTP cache validator
	tag := hex.EncodeToString(sum[:])
	w.Header().Set("ETag", `"`+tag+`"`)
	if strings.Contains(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", ctype)
	_, _ = w.Write(body)
}

func (s *shim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const uni = "/api/v1/server/UniProxy/"
	action, v2 := "", false
	switch {
	case r.URL.Path == "/healthz":
		_, _ = io.WriteString(w, "ok")
		return
	case r.URL.Path == "/api/v2/server/config":
		action, v2 = "config", true
	case strings.HasPrefix(r.URL.Path, uni):
		action = r.URL.Path[len(uni):]
	default:
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if q.Get("token") == "" {
		writeMessage(w, http.StatusInternalServerError, "token is null")
		return
	}
	sum := sha256.Sum256([]byte(q.Get("token")))
	if subtle.ConstantTimeCompare(sum[:], s.tokenHash[:]) != 1 {
		writeMessage(w, http.StatusInternalServerError, "token is error")
		return
	}
	id, err := strconv.ParseInt(q.Get("node_id"), 10, 64)
	if err != nil || id <= 0 {
		writeMessage(w, http.StatusInternalServerError, errNoServer.Error())
		return
	}
	typ := "v2node"
	if !v2 {
		if typ = nodeType(q.Get("node_type")); typ == "" {
			writeMessage(w, http.StatusNotImplemented, "unsupported node type")
			return
		}
	}
	n, err := s.resolve(typ, id)
	if err != nil {
		s.fail(w, n, err)
		return
	}
	post := action == "push" || action == "alive"
	if post != (r.Method == http.MethodPost) {
		writeMessage(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if n.Protocol == "" && action != "config" { // a v2node made in PPanel: ask which protocol it is
		if _, _, err := s.fetchConfig(r.Context(), &n); err != nil {
			s.fail(w, n, err)
			return
		}
	}
	switch action {
	case "config":
		s.config(w, r, n, v2)
	case "user":
		s.users(w, r, n)
	case "push":
		s.push(w, r, n)
	case "alive":
		s.alive(w, r, n)
	case "alivelist":
		s.aliveList(w, r, n)
	default:
		http.NotFound(w, r)
	}
}

// @Summary Get the UniProxy node configuration
// @Description Returns a flat, protocol-dependent object. Legacy VMess/VLESS network options use networkSettings. Only migrated node mappings can be read.
// @Tags v2board
// @Produce json
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param node_type query string true "Original node type" Enums(v2ray,vmess,vless,trojan,shadowsocks,hysteria,hysteria2,tuic,anytls,v2node)
// @Param If-None-Match header string false "ETag from a previous response in the same format"
// @Success 200 {object} v2board.UniProxyConfig
// @Success 304 "Unchanged, no response body"
// @Header 200,304 {string} ETag "Cache validator for this representation"
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v1/server/UniProxy/config [get]
func (s *shim) config(w http.ResponseWriter, r *http.Request, n NodeRef, v2 bool) {
	c, p, err := s.fetchConfig(r.Context(), &n)
	if err != nil {
		s.fail(w, n, err)
		return
	}
	out, err := buildConfig(c, p, v2)
	if err != nil {
		log.Printf("config server=%s: %v", n, err)
		writeMessage(w, http.StatusNotImplemented, err.Error())
		return
	}
	b, _ := json.Marshal(out) // map keys are sorted, so the ETag is stable
	writeTagged(w, r, b, "application/json")
}

// @Summary Get the legacy node user list
// @Description Set X-Response-Format to msgpack for a MessagePack encoding of the same users object. Positive speed limits are reported in Mbps.
// @Tags v2board
// @Produce json,application/x-msgpack
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param node_type query string true "Original node type" Enums(v2ray,vmess,vless,trojan,shadowsocks,hysteria,hysteria2,tuic,anytls,v2node)
// @Param If-None-Match header string false "ETag from a previous response in the same format"
// @Param X-Response-Format header string false "Set to msgpack to request MessagePack"
// @Success 200 {object} v2board.NodeUsers
// @Success 304 "Unchanged, no response body"
// @Header 200,304 {string} ETag "Cache validator for this representation"
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v1/server/UniProxy/user [get]
func (s *shim) users(w http.ResponseWriter, r *http.Request, n NodeRef) {
	var resp struct {
		Users []user `json:"users"`
	}
	if err := s.call(r.Context(), http.MethodGet, "/v1/server/user", n.scope(), nil, &resp); err != nil {
		s.fail(w, n, err)
		return
	}
	s.heartbeat(r.Context(), n)
	users := convertUsers(resp.Users)
	if strings.Contains(r.Header.Get("X-Response-Format"), "msgpack") {
		writeTagged(w, r, packUsers(users), "application/x-msgpack")
		return
	}
	b, _ := json.Marshal(map[string]any{"users": users})
	writeTagged(w, r, b, "application/json")
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil && len(bytes.TrimSpace(b)) > 0 {
		if t := bytes.TrimSpace(b); string(t) == "[]" { // PHP-style empty map
			return true
		}
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "invalid data")
		return false
	}
	return true
}

// @Summary Report traffic from a legacy node
// @Description JSON keys are user IDs and each value is exactly two nonnegative byte deltas in upload, download order. An empty body or [] is accepted. This legacy endpoint has no batch idempotency key.
// @Tags v2board
// @Accept json
// @Produce json
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param node_type query string true "Original node type" Enums(v2ray,vmess,vless,trojan,shadowsocks,hysteria,hysteria2,tuic,anytls,v2node)
// @Param report body v2board.TrafficReport false "Report keyed by decimal user ID"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 400 {object} v2board.ErrorResponse "Invalid report"
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v1/server/UniProxy/push [post]
func (s *shim) push(w http.ResponseWriter, r *http.Request, n NodeRef) {
	var in map[string][]int64
	if !decode(w, r, &in) {
		return
	}
	type entry struct {
		UID      int64 `json:"uid"`
		Upload   int64 `json:"upload"`
		Download int64 `json:"download"`
	}
	var list []entry
	for k, v := range in {
		uid, err := strconv.ParseInt(k, 10, 64)
		if err != nil || uid <= 0 || len(v) != 2 || v[0] < 0 || v[1] < 0 {
			writeMessage(w, http.StatusBadRequest, "invalid traffic data")
			return
		}
		if v[0] != 0 || v[1] != 0 {
			list = append(list, entry{uid, v[0], v[1]})
		}
	}
	if len(list) > 0 {
		if err := s.call(r.Context(), http.MethodPost, "/v1/server/push", n.scope(), map[string]any{"traffic": list}, nil); err != nil {
			s.fail(w, n, err)
			return
		}
	}
	writeOK(w)
}

// @Summary Report online addresses from a legacy node
// @Description JSON keys are user IDs and each value is a list of IP strings. An optional _node suffix is stripped. Up to 10000 valid entries are forwarded. An empty body or [] is accepted.
// @Tags v2board
// @Accept json
// @Produce json
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param node_type query string true "Original node type" Enums(v2ray,vmess,vless,trojan,shadowsocks,hysteria,hysteria2,tuic,anytls,v2node)
// @Param report body v2board.OnlineReport false "Report keyed by decimal user ID"
// @Success 200 {object} v2board.DataResponse{data=boolean}
// @Failure 400 {object} v2board.ErrorResponse "Invalid report"
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v1/server/UniProxy/alive [post]
func (s *shim) alive(w http.ResponseWriter, r *http.Request, n NodeRef) {
	var in map[string][]string
	if !decode(w, r, &in) {
		return
	}
	type entry struct {
		UID int64  `json:"uid"`
		IP  string `json:"ip"`
	}
	var list []entry
	for k, ips := range in {
		uid, err := strconv.ParseInt(k, 10, 64)
		if err != nil || uid <= 0 {
			continue
		}
		for _, raw := range ips {
			ip, _, _ := strings.Cut(raw, "_") // "<ip>_<node>"
			if net.ParseIP(ip) != nil && len(list) < maxOnline {
				list = append(list, entry{uid, ip})
			}
		}
	}
	if len(list) > 0 {
		if err := s.call(r.Context(), http.MethodPost, "/v1/server/online", n.scope(), map[string]any{"users": list}, nil); err != nil {
			s.fail(w, n, err)
			return
		}
	}
	writeOK(w)
}

// @Summary Get legacy online device counts
// @Description Returns positive counts keyed by user ID in the alive object.
// @Tags v2board
// @Produce json
// @Security V2BoardNodeToken
// @Param node_id query int64 true "Positive legacy node ID" minimum(1)
// @Param node_type query string true "Original node type" Enums(v2ray,vmess,vless,trojan,shadowsocks,hysteria,hysteria2,tuic,anytls,v2node)
// @Success 200 {object} v2board.OnlineCounts
// @Failure 500 {object} v2board.ErrorResponse "Invalid node token, node ID or unknown node mapping"
// @Failure 502 {object} v2board.ErrorResponse "Upstream request failed"
// @Failure 501 {object} v2board.ErrorResponse "Unsupported node type or configuration"
// @Router /api/v1/server/UniProxy/alivelist [get]
func (s *shim) aliveList(w http.ResponseWriter, r *http.Request, n NodeRef) {
	var resp struct {
		Alive map[string]int64 `json:"alive"`
	}
	if err := s.call(r.Context(), http.MethodGet, "/v1/server/alivelist", n.scope(), nil, &resp); err != nil {
		s.fail(w, n, err)
		return
	}
	out := map[string]int64{}
	for k, v := range resp.Alive {
		if v > 0 {
			out[k] = v
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"alive": out})
}

func writeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"data":true}`)
}
