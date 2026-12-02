package node

import (
	"errors"
	"strings"

	"uuid"
)

var ErrListenerConflict = errors.New("listener configuration conflict")
var ErrListenerMissing = errors.New("listener not found")

func ValidListenerID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u[6]>>4 == 4 && u[8]>>6 == 2 && u.String() == id
}

func Scope(protocol, id string) string {
	if id == "" {
		return protocol
	}
	return protocol + "/" + id
}
func SplitScope(scope string) (string, string) {
	typ, id, _ := strings.Cut(scope, "/")
	id, _, _ = strings.Cut(id, "/")
	return typ, id
}

// MatchListener binds one subscription node to one server-side configuration.
func MatchListener(p Protocol, n *Node) bool {
	return normalizeProtocolType(p.Type) == normalizeProtocolType(n.Protocol) && p.ListenerID == n.ListenerID
}

type ListenerAccount struct {
	Revision     int64  `gorm:"primaryKey;autoIncrement:false"`
	ServerID     int64  `gorm:"primaryKey;autoIncrement:false"`
	ListenerID   string `gorm:"primaryKey"`
	Protocol     string
	ReceiptScope string
	Ratio        float64
}

func (ListenerAccount) TableName() string { return "node_listener_accounts" }

type ListenerGrant struct {
	Revision    int64  `gorm:"primaryKey;autoIncrement:false"`
	ServerID    int64  `gorm:"primaryKey;autoIncrement:false"`
	ListenerID  string `gorm:"primaryKey"`
	SubscribeID int64  `gorm:"primaryKey;autoIncrement:false"`
	UserID      int64
}

func (ListenerGrant) TableName() string { return "node_listener_grants" }

func CanonicalType(raw string) string { return normalizeProtocolType(raw) }

// ProtocolNames starts with the stored name and includes older node API spellings.
func ProtocolNames(raw string) []string {
	switch typ := CanonicalType(raw); typ {
	case "hysteria":
		return []string{typ, "hysteria2"}
	case "shadowsocksr":
		return []string{typ, "ssr", "shadowsocks-r"}
	default:
		return []string{typ}
	}
}

var ErrInvalidListener = errors.New("invalid listener identity")
