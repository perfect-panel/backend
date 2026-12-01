package v2board

import (
	"encoding/json"
	"testing"
)

// TestSameAsV2compat holds the answers of the v2compat that ran in production
// (VLESS only), byte for byte.
func TestSameAsV2compat(t *testing.T) {
	protocols := []string{
		`{"type":"vless","port":443,"enable":true,"security":"reality","sni":"a.example","transport":"tcp","flow":"xtls-rprx-vision","reality_server_addr":"a.example","reality_server_port":443,"reality_private_key":"PRIV","reality_public_key":"PUB","reality_short_id":"0123abcd"}`,
		`{"type":"vless","port":80,"enable":true,"transport":"ws","path":"/p","host":"h.example"}`,
		`{"type":"vless","port":80,"enable":true,"security":"tls","sni":"s.example","transport":"grpc","service_name":"svc"}`,
		`{"type":"vless","port":80,"enable":true,"transport":"xhttp","path":"/p","host":"h.example"}`,
	}
	want := []string{
		`{"base_config":{"pull_interval":30,"push_interval":60},"encryption":null,"encryption_settings":null,"flow":"xtls-rprx-vision","network":"tcp","networkSettings":null,"server_port":443,"tls":2,"tls_settings":{"dest":"a.example","private_key":"PRIV","public_key":"PUB","server_name":"a.example","server_port":"443","short_id":"0123abcd"}}`,
		`{"base_config":{"device_online_min_traffic":0,"node_report_min_traffic":5,"pull_interval":30,"push_interval":60},"cipher":null,"congestion_control":null,"down_mbps":0,"encryption":null,"encryption_settings":null,"flow":"xtls-rprx-vision","ignore_client_bandwidth":true,"listen_ip":"0.0.0.0","network":"tcp","network_settings":null,"obfs":null,"obfs_password":null,"padding_scheme":null,"protocol":"vless","server_port":443,"tls":2,"tls_settings":{"allow_insecure":"0","cert_mode":"self","dest":"a.example","private_key":"PRIV","public_key":"PUB","reject_unknown_sni":"0","server_name":"a.example","server_port":"443","short_id":"0123abcd"},"up_mbps":0,"zero_rtt_handshake":false}`,
		`{"base_config":{"pull_interval":30,"push_interval":60},"encryption":null,"encryption_settings":null,"flow":null,"network":"ws","networkSettings":{"headers":{"Host":"h.example"},"path":"/p"},"server_port":80,"tls":0,"tls_settings":null}`,
		`{"base_config":{"device_online_min_traffic":0,"node_report_min_traffic":5,"pull_interval":30,"push_interval":60},"cipher":null,"congestion_control":null,"down_mbps":0,"encryption":null,"encryption_settings":null,"flow":null,"ignore_client_bandwidth":true,"listen_ip":"0.0.0.0","network":"ws","network_settings":{"headers":{"Host":"h.example"},"path":"/p"},"obfs":null,"obfs_password":null,"padding_scheme":null,"protocol":"vless","server_port":80,"tls":0,"tls_settings":null,"up_mbps":0,"zero_rtt_handshake":false}`,
		`{"base_config":{"pull_interval":30,"push_interval":60},"encryption":null,"encryption_settings":null,"flow":null,"network":"grpc","networkSettings":{"serviceName":"svc"},"server_port":80,"tls":1,"tls_settings":{"server_name":"s.example"}}`,
		`{"base_config":{"device_online_min_traffic":0,"node_report_min_traffic":5,"pull_interval":30,"push_interval":60},"cipher":null,"congestion_control":null,"down_mbps":0,"encryption":null,"encryption_settings":null,"flow":null,"ignore_client_bandwidth":true,"listen_ip":"0.0.0.0","network":"grpc","network_settings":{"serviceName":"svc"},"obfs":null,"obfs_password":null,"padding_scheme":null,"protocol":"vless","server_port":80,"tls":1,"tls_settings":{"allow_insecure":"0","cert_mode":"self","reject_unknown_sni":"0","server_name":"s.example"},"up_mbps":0,"zero_rtt_handshake":false}`,
		`{"base_config":{"pull_interval":30,"push_interval":60},"encryption":null,"encryption_settings":null,"flow":null,"network":"xhttp","networkSettings":{"host":"h.example","path":"/p"},"server_port":80,"tls":0,"tls_settings":null}`,
		`{"base_config":{"device_online_min_traffic":0,"node_report_min_traffic":5,"pull_interval":30,"push_interval":60},"cipher":null,"congestion_control":null,"down_mbps":0,"encryption":null,"encryption_settings":null,"flow":null,"ignore_client_bandwidth":true,"listen_ip":"0.0.0.0","network":"xhttp","network_settings":{"host":"h.example","path":"/p"},"obfs":null,"obfs_password":null,"padding_scheme":null,"protocol":"vless","server_port":80,"tls":0,"tls_settings":null,"up_mbps":0,"zero_rtt_handshake":false}`,
	}
	for i, w := range want {
		var p protocol
		if err := json.Unmarshal([]byte(protocols[i/2]), &p); err != nil {
			t.Fatal(err)
		}
		m, err := buildConfig(&serverConfig{5, 60, 30, nil}, &p, i%2 == 1)
		b, _ := json.Marshal(m)
		if err != nil || string(b) != w {
			t.Errorf("%d:\n got %s\nwant %s (%v)", i, b, w, err)
		}
	}
}
