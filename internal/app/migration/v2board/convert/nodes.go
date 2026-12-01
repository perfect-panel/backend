package convert

import (
	"crypto/md5" //nolint:gosec // G501: V2Board wire compatibility
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/perfect-panel/backend/internal/app/migration/v2board/v2b"
)

// Protocol is the part of PPanel's server protocol a v2board node can use.
type Protocol struct {
	Type                 string         `json:"type"`
	Port                 int64          `json:"port"`
	Version              int            `json:"version,omitempty"`
	Enable               bool           `json:"enable"`
	Security             string         `json:"security,omitempty"`
	SNI                  string         `json:"sni,omitempty"`
	AllowInsecure        bool           `json:"allow_insecure,omitempty"`
	Fingerprint          string         `json:"fingerprint,omitempty"`
	RealityServerAddr    string         `json:"reality_server_addr,omitempty"`
	RealityServerPort    int64          `json:"reality_server_port,omitempty"`
	RealityPrivateKey    string         `json:"reality_private_key,omitempty"`
	RealityPublicKey     string         `json:"reality_public_key,omitempty"`
	RealityShortID       string         `json:"reality_short_id,omitempty"`
	Transport            string         `json:"transport,omitempty"`
	Host                 string         `json:"host,omitempty"`
	Path                 string         `json:"path,omitempty"`
	ServiceName          string         `json:"service_name,omitempty"`
	Cipher               string         `json:"cipher,omitempty"`
	ServerKey            string         `json:"server_key,omitempty"`
	Plugin               string         `json:"plugin,omitempty"`
	PluginOptions        map[string]any `json:"plugin_opts,omitempty"`
	Flow                 string         `json:"flow,omitempty"`
	AcceptProxyProtocol  bool           `json:"accept_proxy_protocol,omitempty"`
	HopPorts             string         `json:"hop_ports,omitempty"`
	ObfsPassword         string         `json:"obfs_password,omitempty"`
	DisableSNI           bool           `json:"disable_sni,omitempty"`
	ReduceRtt            bool           `json:"reduce_rtt,omitempty"`
	UDPRelayMode         string         `json:"udp_relay_mode,omitempty"`
	CongestionController string         `json:"congestion_controller,omitempty"`
	PaddingScheme        string         `json:"padding_scheme,omitempty"`
	UpMbps               int64          `json:"up_mbps,omitempty"`
	DownMbps             int64          `json:"down_mbps,omitempty"`
	Obfs                 string         `json:"obfs,omitempty"`
	XhttpMode            string         `json:"xhttp_mode,omitempty"`
	XhttpExtra           string         `json:"xhttp_extra,omitempty"`
	Ratio                float64        `json:"ratio,omitempty"`
	CertMode             string         `json:"cert_mode,omitempty"`
	CertDNSProvider      string         `json:"cert_dns_provider,omitempty"`
	CertDNSEnv           string         `json:"cert_dns_env"`
}

// NodeProblem is why a node cannot be expressed exactly. Drop means the node
// is left out when the operator accepts it.
type NodeProblem struct {
	Code, Detail string
	Hard, Drop   bool
}

type nodeReader struct {
	typ      string
	r        v2b.Row
	created  int64 // the parent's, as v2board derives SS2022 keys from it
	certMode string
	problems []NodeProblem
}

func (n *nodeReader) problem(code, detail string) {
	n.problems = append(n.problems, NodeProblem{Code: code, Detail: detail})
}
func (n *nodeReader) refuse(code, detail string) {
	n.problems = append(n.problems, NodeProblem{code, detail, false, true})
}
func (n *nodeReader) hard(code, detail string) {
	n.problems = append(n.problems, NodeProblem{code, detail, true, false})
}
func (n *nodeReader) setting(where, key string) { n.problem("node-setting", where+"."+key) }

// object decodes a JSON column; keys that are empty are dropped.
func (n *nodeReader) object(col string) map[string]any {
	s := strings.TrimSpace(n.r.Str(col))
	if s == "" || s == "null" || s == "[]" || s == "{}" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		n.hard("node-json", col)
		return nil
	}
	for k, v := range m {
		if blank(v) {
			delete(m, k)
		}
	}
	return m
}

func blank(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == "" || x == "0"
	case bool:
		return !x
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func isOn(v any) bool { return !blank(v) && text(v) != "false" }

// rest reports every key the mapping did not use.
func (n *nodeReader) rest(where string, m map[string]any, known ...string) {
	var left []string
	for k := range m {
		found := false
		for _, x := range known {
			found = found || x == k
		}
		if !found {
			left = append(left, k)
		}
	}
	sort.Strings(left)
	for _, k := range left {
		n.setting(where, k)
	}
}

func (n *nodeReader) transport(p *Protocol, network string, col string) {
	m := n.object(col)
	p.Transport = network
	accept := func() {
		p.AcceptProxyProtocol = isOn(m["acceptProxyProtocol"])
	}
	switch network {
	case "", "tcp":
		p.Transport = "tcp"
		accept()
		if h, ok := m["header"].(map[string]any); ok {
			if t := text(h["type"]); t != "" && t != "none" {
				n.refuse("node-transport", "tcp header "+t)
			}
		}
		n.rest(col, m, "header", "acceptProxyProtocol")
	case "ws":
		accept()
		p.Path = text(m["path"])
		if h, ok := m["headers"].(map[string]any); ok {
			p.Host = text(h["Host"])
			n.rest(col+".headers", h, "Host")
		}
		n.rest(col, m, "path", "headers", "acceptProxyProtocol")
	case "grpc":
		p.ServiceName = text(m["serviceName"])
		n.rest(col, m, "serviceName")
	case "httpupgrade":
		accept()
		p.Path, p.Host = text(m["path"]), text(m["host"])
		n.rest(col, m, "path", "host", "acceptProxyProtocol")
	case "xhttp":
		p.Path, p.Host, p.XhttpMode = text(m["path"]), text(m["host"]), text(m["mode"])
		if x, ok := m["extra"]; ok {
			if s, ok := x.(string); ok {
				p.XhttpExtra = s
			} else {
				b, _ := json.Marshal(x)
				p.XhttpExtra = string(b)
			}
		}
		n.rest(col, m, "path", "host", "mode", "extra")
	default:
		n.refuse("node-transport", network)
	}
}

var domain = regexp.MustCompile(`^[A-Za-z0-9.-]+\.[A-Za-z][A-Za-z0-9-]*$`)

func (n *nodeReader) cert(p *Protocol) {
	p.Security = "tls"
	if p.SNI == "" {
		if h := n.r.Str("host"); domain.MatchString(h) && net.ParseIP(h) == nil {
			p.SNI = h // what a client uses without one
		} else {
			n.hard("node-sni", "")
		}
	}
	if p.CertMode == "" {
		p.CertMode = n.certMode
	}
	if p.CertMode == "" {
		n.hard("node-cert-mode", "")
	}
}

// tls reads a tls/tls_settings pair: 0 none, 1 TLS, 2 REALITY.
func (n *nodeReader) tls(p *Protocol, mode int64, col string) {
	m := n.object(col)
	switch mode {
	case 0:
		return
	case 1:
		p.SNI, p.AllowInsecure, p.Fingerprint = text(m["server_name"]), isOn(m["allow_insecure"]), text(m["fingerprint"])
		switch cm := text(m["cert_mode"]); cm {
		case "", "none", "remote":
		case "file", "self", "http", "dns":
			p.CertMode = cm
			if cm == "dns" {
				p.CertDNSProvider, p.CertDNSEnv = text(m["provider"]), dnsEnv(m["dns_env"])
			}
		default:
			n.setting(col, "cert_mode")
		}
		n.cert(p)
		n.rest(col, m, "server_name", "allow_insecure", "fingerprint", "cert_mode", "provider", "dns_env", "cert_file", "key_file", "tls_cert", "tls_key",
			"reject_unknown_sni", "private_key", "public_key", "short_id", "server_port", "dest", "ech", "ech_key", "ech_config", "ech_server_name", "pinned_peer_cert_sha256")
		lost := []string{"ech", "pinned_peer_cert_sha256", "reject_unknown_sni"}
		switch text(m["cert_mode"]) {
		case "file": // PPanel keeps no paths; v2node needs them
			lost = append(lost, "cert_file", "key_file")
		case "remote":
			lost = append(lost, "tls_cert", "tls_key")
		case "dns":
			if e := p.CertDNSEnv; strings.Contains(e, ",") && !strings.Contains(e, "\n") {
				lost = append(lost, "dns_env") // PPanel wants one NAME=VALUE per line
			}
		}
		for _, k := range lost {
			if !blank(m[k]) {
				n.setting(col, k)
			}
		}
	case 2:
		p.Security = "reality"
		p.SNI, p.RealityServerAddr = text(m["server_name"]), text(m["dest"])
		p.RealityPrivateKey, p.RealityPublicKey, p.RealityShortID = text(m["private_key"]), text(m["public_key"]), text(m["short_id"])
		p.Fingerprint = text(m["fingerprint"])
		if p.Fingerprint == "" {
			p.Fingerprint = "chrome"
		}
		p.RealityServerPort = 443
		if s := text(m["server_port"]); s != "" {
			v, err := strconv.ParseInt(s, 10, 64)
			if err != nil || v < 1 || v > 65535 {
				n.hard("node-reality", "server_port")
			}
			p.RealityServerPort = v
		}
		if p.RealityServerAddr == "" {
			p.RealityServerAddr = p.SNI
		}
		if p.SNI == "" || p.RealityPrivateKey == "" || p.RealityPublicKey == "" || p.RealityShortID == "" {
			n.hard("node-reality", "")
		}
		n.rest(col, m, "server_name", "dest", "server_port", "private_key", "public_key", "short_id", "fingerprint", "allow_insecure", "cert_mode", "reject_unknown_sni", "cert_file", "key_file", "provider", "dns_env", "ech", "ech_key", "ech_config", "ech_server_name", "pinned_peer_cert_sha256", "tls_cert", "tls_key", "xver")
		if !blank(m["xver"]) {
			n.setting(col, "xver")
		}
	default:
		n.hard("node-tls", id(mode))
	}
}

func dnsEnv(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		var l []string
		for k, y := range x {
			l = append(l, k+"="+text(y))
		}
		sort.Strings(l)
		return strings.Join(l, "\n")
	case []any:
		var l []string
		for _, y := range x {
			l = append(l, text(y))
		}
		return strings.Join(l, "\n")
	}
	return ""
}

func padding(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" || s == "[]" {
		return "", true
	}
	var l []string
	if json.Unmarshal([]byte(s), &l) == nil {
		return strings.Join(l, "\n"), true
	}
	return s, !strings.HasPrefix(s, "[") && !strings.HasPrefix(s, "{")
}

// SS2022Key is the server key v2board derives for a Shadowsocks 2022 node.
func SS2022Key(cipher string, created int64) (string, bool) {
	n := map[string]int{"2022-blake3-aes-128-gcm": 16, "2022-blake3-aes-256-gcm": 32}[cipher]
	if n == 0 {
		return "", !strings.HasPrefix(cipher, "2022-")
	}
	sum := md5.Sum([]byte(id(created))) //nolint:gosec // G401: reproduce the existing Shadowsocks server key
	return hex.EncodeToString(sum[:])[:n], true
}

func (n *nodeReader) shadowsocks(p *Protocol) {
	p.Cipher = n.r.Str("cipher")
	var ok bool
	if p.ServerKey, ok = SS2022Key(p.Cipher, n.created); !ok || p.Cipher == "" {
		n.refuse("node-cipher", p.Cipher)
	}
}

func (n *nodeReader) obfs(p *Protocol, mode, host, path string) {
	if path != "" && path != "/" {
		n.setting("obfs", "path")
	}
	p.Plugin, p.PluginOptions = "obfs", map[string]any{"mode": mode}
	if host != "" {
		p.PluginOptions["host"] = host
	}
}

func (n *nodeReader) hysteria2(p *Protocol) {
	p.UpMbps, p.DownMbps = n.r.Int("up_mbps"), n.r.Int("down_mbps")
	switch o := n.r.Str("obfs"); o {
	case "", "none":
	case "salamander":
		p.Obfs, p.ObfsPassword = o, n.r.Str("obfs_password")
	default:
		n.refuse("node-obfs", o)
	}
}

func (n *nodeReader) tuic(p *Protocol) {
	p.Version, p.DisableSNI, p.ReduceRtt = 5, n.r.Int("disable_sni") == 1, n.r.Int("zero_rtt_handshake") == 1
	p.UDPRelayMode, p.CongestionController = n.r.Str("udp_relay_mode"), n.r.Str("congestion_control")
}

func (n *nodeReader) anytls(p *Protocol) {
	s, ok := padding(n.r.Str("padding_scheme"))
	if !ok {
		n.hard("node-json", "padding_scheme")
	}
	p.PaddingScheme = s
}

func (n *nodeReader) encryption() {
	if e := n.r.Str("encryption"); e != "" && e != "none" {
		n.refuse("node-encryption", e)
	}
}

func (n *nodeReader) flow(p *Protocol) {
	switch f := n.r.Str("flow"); f {
	case "", "none":
	case "xtls-rprx-vision":
		p.Flow = f
	default:
		n.refuse("node-flow", f)
	}
}

// plainTLS fills the plain server_name/insecure columns of the older tables.
func (n *nodeReader) plainTLS(p *Protocol, insecure string) {
	p.SNI, p.AllowInsecure = n.r.Str("server_name"), n.r.Int(insecure) == 1
	n.cert(p)
}

func (n *nodeReader) read() Protocol {
	r := n.r
	p := Protocol{Type: n.typ, Enable: true, Port: r.Int("server_port")}
	if p.Port < 1 || p.Port > 65535 {
		n.hard("node-port", "server_port")
	}
	if rate, err := strconv.ParseFloat(strings.TrimSpace(r.Str("rate")), 64); err != nil || rate < 0 || rate >= 100 {
		n.hard("node-rate", "")
	} else if p.Ratio = rate; rate == 0 {
		n.problem("node-rate-zero", "") // PPanel reads 0 as the default, 1
	}
	if s := strings.TrimSpace(r.Str("route_id")); s != "" && s != "[]" && s != "null" {
		n.problem("node-route", "")
	}
	switch n.typ {
	case "vless":
		n.encryption()
		n.flow(&p)
		n.transport(&p, r.Str("network"), "network_settings")
		n.tls(&p, r.Int("tls"), "tls_settings")
	case "vmess":
		n.transport(&p, r.Str("network"), "networkSettings")
		if r.Int("tls") != 0 {
			m := n.object("tlsSettings")
			p.SNI, p.AllowInsecure = text(m["serverName"]), isOn(m["allowInsecure"])
			n.cert(&p)
			n.rest("tlsSettings", m, "serverName", "allowInsecure")
		}
		for _, col := range []string{"rules", "ruleSettings", "dnsSettings"} {
			if n.object(col) != nil {
				n.setting("vmess", col)
			}
		}
	case "trojan":
		n.transport(&p, r.Str("network"), "network_settings")
		n.plainTLS(&p, "allow_insecure")
	case "shadowsocks":
		n.shadowsocks(&p)
		switch o := r.Str("obfs"); o {
		case "":
		case "http":
			m := n.object("obfs_settings")
			n.obfs(&p, "http", text(m["host"]), text(m["path"]))
			n.rest("obfs_settings", m, "host", "path")
		default:
			n.refuse("node-obfs", o)
		}
	case "hysteria":
		if v := r.Int("version"); v != 2 {
			n.refuse("node-protocol", "hysteria "+id(v))
		}
		n.hysteria2(&p)
		n.plainTLS(&p, "insecure")
	case "tuic":
		n.tuic(&p)
		n.plainTLS(&p, "insecure")
	case "anytls":
		n.anytls(&p)
		n.plainTLS(&p, "insecure")
	case "v2node":
		n.v2node(&p)
	}
	return p
}

func (n *nodeReader) v2node(p *Protocol) {
	r := n.r
	p.Type = r.Str("protocol")
	network := r.Str("network")
	if s := r.Str("listen_ip"); s != "" && s != "0.0.0.0" && s != "::" {
		n.setting("v2node", "listen_ip")
	}
	if s := strings.TrimSpace(r.Str("trusted_x_forwarded_for")); s != "" && s != "[]" && s != "null" {
		n.setting("v2node", "trusted_x_forwarded_for")
	}
	tls := r.Int("tls")
	switch p.Type {
	case "vless":
		n.encryption()
		n.flow(p)
		n.transport(p, network, "network_settings")
	case "vmess":
		n.transport(p, network, "network_settings")
	case "trojan":
		n.transport(p, network, "network_settings")
		if tls == 0 {
			n.refuse("node-tls", "trojan without TLS")
		}
	case "shadowsocks":
		n.shadowsocks(p)
		m := n.object("network_settings")
		switch network {
		case "", "tcp":
			n.rest("network_settings", m, "header")
		case "http":
			n.obfs(p, "http", text(m["Host"]), text(m["path"]))
			n.rest("network_settings", m, "Host", "path")
		default:
			n.refuse("node-transport", network)
		}
		if tls != 0 {
			n.refuse("node-tls", "shadowsocks with TLS")
		}
		return
	case "hysteria2":
		p.Type = "hysteria"
		n.hysteria2(p)
		tls = 1
	case "tuic":
		n.tuic(p)
		tls = 1
	case "anytls":
		n.anytls(p)
		if tls == 0 {
			tls = 1
		}
	default:
		n.refuse("node-protocol", p.Type)
		return
	}
	n.tls(p, tls, "tls_settings")
}

var nodeMessages = map[string]string{
	"node-protocol":    "节点协议 PPanel 没有等价物（例如 Hysteria1）；接受后整个节点不导入",
	"node-transport":   "节点传输方式 PPanel 没有等价物（例如 kcp/quic/h2、tcp+http 伪装）；接受后整个节点不导入",
	"node-encryption":  "VLESS encryption 没有实现；接受后整个节点不导入",
	"node-flow":        "VLESS flow 不是 xtls-rprx-vision；接受后整个节点不导入",
	"node-cipher":      "Shadowsocks 加密方式不支持；接受后整个节点不导入",
	"node-obfs":        "混淆方式不支持；接受后整个节点不导入",
	"node-setting":     "节点有 PPanel 没有的设置；接受后这些设置丢失",
	"node-route":       "节点绑定了路由规则（route_id），PPanel 没有对应；接受后规则丢失",
	"node-rate-zero":   "节点倍率为 0：PPanel 把 0 当作 1 倍；接受后按 1 倍计费",
	"node-port-range":  "节点端口是一段范围，PPanel 只能存一个；接受后用第一个端口",
	"node-child":       "子节点的协议参数与父节点不同，PPanel 的节点共用父服务器的参数；接受后按父节点的来",
	"node-json":        "节点的 JSON 列解析不了",
	"node-sni":         "TLS 节点没有 SNI，地址也不是域名；PPanel 不会下发这样的节点",
	"node-cert-mode":   "TLS 节点必须有 cert_mode（file/self/http/dns），v2board 没存：请填配置 nodes.cert_mode 或 nodes.cert_mode_by_node",
	"node-reality":     "REALITY 参数不全或无效",
	"node-tls":         "节点的 tls 取值与协议不符",
	"node-port":        "节点端口无效",
	"node-rate":        "节点倍率无效或 ≥ 100",
	"node-parent":      "子节点的父节点不存在或本身也是子节点",
	"node-group":       "节点的权限组（group_id）读不懂",
	"node-text":        "节点名称、地址或标签超过 PPanel 的长度",
	"node-other-table": "有本程序不认识的节点表且不是空的",
	"node-none":        "没有任何可导入的节点",
}

type srcNode struct {
	key    string // "vmess:3", also how nodes identify themselves
	typ    string
	row    v2b.Row
	parent string
	proto  Protocol
	drop   bool
	id     int64
}

// GroupTags are the node's permission groups as PPanel tags.
func GroupTags(groupID string) (string, error) {
	l, err := csvInts(groupID)
	if err != nil {
		return "", err
	}
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	s := make([]string, 0, len(l))
	for i, g := range l {
		if i == 0 || l[i-1] != g {
			s = append(s, "g"+id(g))
		}
	}
	return strings.Join(s, ","), nil
}

func (c *converter) convertNodes() {
	servers := c.table("servers", "id", "name", "country", "city", "ratio", "address", "sort", "protocols", "created_at", "updated_at")
	nodes := c.table("nodes", "id", "name", "tags", "port", "address", "server_id", "protocol", "enabled", "sort", "created_at", "updated_at")
	for _, t := range v2bOther(c.d) {
		c.block("node-other-table", t, nodeMessages["node-other-table"])
	}
	all, byKey := c.readNodes()
	kept := 0
	for _, s := range all {
		if s.drop {
			continue
		}
		kept++
		r, owner := s.row, s
		if s.parent != "" {
			owner = byKey[s.parent]
		}
		c.out.Nodes[s.key] = NodeRef{owner.id, owner.proto.Type}
		name, host := r.Str("name"), strings.TrimSpace(r.Str("host"))
		tags, err := GroupTags(r.Str("group_id"))
		if err != nil {
			c.block("node-group", s.key, nodeMessages["node-group"])
		}
		if runes(name) > 100 || runes(host) > 100 || len(tags) > 255 || host == "" {
			c.block("node-text", s.key, nodeMessages["node-text"])
		}
		at, up := c.time(r.Int("created_at")), c.time(r.Int("updated_at"))
		port, hop, err := ports(r.Str("port"))
		switch {
		case err != nil:
			c.block("node-port", s.key, nodeMessages["node-port"])
		case hop != "" && owner.proto.Type == "hysteria":
			if s == owner {
				s.proto.HopPorts = hop
			}
			c.warn("node-hop", s.key, "Hysteria2 端口跳跃：范围写进 hop_ports（给客户端），节点上的端口转发仍要自己保留")
		case hop != "":
			c.ask("node-port-range", s.key, nodeMessages["node-port-range"])
		}
		if s == owner {
			b, _ := json.Marshal([]Protocol{s.proto})
			servers.add(s.id, clip(name, 100), "", "", strconv.FormatFloat(s.proto.Ratio, 'f', 2, 64), clip(host, 100), r.Int("sort"), string(b), at, up)
		}
		nodes.add(s.id, clip(name, 100), tags, port, host, owner.id, owner.proto.Type, flag(r.Int("show") == 1), max(r.Int("sort"), 0), at, up)
	}
	if kept == 0 {
		c.warn("node-none", "", nodeMessages["node-none"])
	}
}

func (c *converter) readNodes() ([]*srcNode, map[string]*srcNode) {
	var all []*srcNode
	byKey := map[string]*srcNode{}
	for _, typ := range v2b.NodeTables {
		for _, r := range c.d.T("v2_server_" + typ).All() {
			s := &srcNode{key: typ + ":" + id(r.ID()), typ: typ, row: r}
			if p := r.Int("parent_id"); p > 0 {
				s.parent = typ + ":" + id(p)
			}
			all = append(all, s)
			byKey[s.key] = s
		}
	}
	c.allocateNodeIDs(all)
	for _, s := range all {
		n := &nodeReader{typ: s.typ, r: s.row, created: s.row.Int("created_at"), certMode: c.cfg.Nodes.CertMode}
		if m := c.cfg.Nodes.CertModeByNode[s.key]; m != "" {
			n.certMode = m
		}
		if s.parent != "" {
			if p := byKey[s.parent]; p == nil || p.parent != "" {
				c.block("node-parent", s.key, nodeMessages["node-parent"])
				s.drop = true
				continue
			}
			n.created = byKey[s.parent].row.Int("created_at")
		}
		s.proto = n.read()
		for _, p := range n.problems {
			label := s.key
			if p.Detail != "" && !p.Hard {
				label += " " + p.Detail
			}
			if p.Hard {
				c.block(p.Code, s.key, nodeMessages[p.Code])
				continue
			}
			c.ask(p.Code, label, nodeMessages[p.Code])
			s.drop = s.drop || p.Drop
		}
	}
	for _, s := range all {
		if s.parent != "" && !s.drop {
			p := byKey[s.parent]
			if p.drop {
				s.drop = true
				continue
			}
			a, b := s.proto, p.proto
			a.Port, a.Ratio, a.HopPorts, a.CertMode, a.CertDNSEnv, a.CertDNSProvider = b.Port, b.Ratio, b.HopPorts, b.CertMode, b.CertDNSEnv, b.CertDNSProvider
			x, _ := json.Marshal(a)
			y, _ := json.Marshal(b)
			if string(x) != string(y) {
				c.ask("node-child", s.key, nodeMessages["node-child"])
			}
		}
	}
	return all, byKey
}

func (c *converter) allocateNodeIDs(all []*srcNode) {
	// Ids stay when no two tables use the same one; a later table's clash
	// moves to a fixed offset, so that a rerun gives the same ids.
	used := map[int64]bool{}
	for _, s := range all {
		s.id = s.row.ID()
		for i := range v2b.NodeTables {
			if v2b.NodeTables[i] == s.typ && used[s.id] {
				for used[s.id] {
					s.id += int64(i+1) * 100000
				}
				c.warn("node-renumbered", s.key, "节点 id 在不同协议的表之间重复，PPanel 里换了编号；compat 会按“类型:原 id”对应，节点端不用改")
			}
		}
		used[s.id] = true
	}
}

// ports reads "443", "20000-30000" or "443,20000-30000".
func ports(s string) (first int64, hop string, err error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	head, _, list := strings.Cut(s, ",")
	lo, _, ranged := strings.Cut(head, "-")
	first, err = strconv.ParseInt(lo, 10, 64)
	if err != nil || first < 1 || first > 65535 {
		return 0, "", fmt.Errorf("port")
	}
	if list || ranged {
		hop = s
	}
	return first, hop, nil
}

func v2bOther(d *v2b.Data) []string {
	var out []string
	for t, n := range d.OtherNodes {
		if n > 0 {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}
