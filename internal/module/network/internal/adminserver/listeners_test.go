package adminserver

import (
	"errors"
	"testing"

	dto "github.com/perfect-panel/backend/internal/module/network/contract"
	"github.com/perfect-panel/backend/internal/module/network/entity/node"
)

func TestListenerActivationAndExplicitRollback(t *testing.T) {
	server := &node.Server{}
	apply := func(req dto.UpdateServerRequest) ([]node.Protocol, error) {
		ps, e := server.UnmarshalProtocols()
		if e != nil {
			return nil, e
		}
		copy := *server
		next, e := editedProtocols(&copy, &req, ps)
		if e != nil {
			return nil, e
		}
		if e = copy.MarshalProtocols(next); e != nil {
			return nil, e
		}
		*server = copy
		return next, nil
	}
	v := dto.Protocol{Type: "vless", Port: 443, Enable: true}
	if _, e := apply(dto.UpdateServerRequest{Protocols: []dto.Protocol{v}}); e != nil {
		t.Fatal(e)
	}
	first, e := apply(dto.UpdateServerRequest{ListenerMode: true, Protocols: []dto.Protocol{v}})
	if e != nil {
		t.Fatal(e)
	}
	id := first[0].ListenerID
	v.ListenerID = id
	if _, e = apply(dto.UpdateServerRequest{Protocols: []dto.Protocol{v}}); !errors.Is(e, node.ErrListenerConflict) {
		t.Fatal("old editor dropped the instance configuration", e)
	}
	copyV := v
	copyV.ListenerID = ""
	copyV.Port = 8443
	ps, e := apply(dto.UpdateServerRequest{ListenerMode: true, ListenerRevision: 1, Protocols: []dto.Protocol{v, copyV}})
	if e != nil {
		t.Fatal(e)
	}
	copyV.ListenerID = ps[1].ListenerID
	if _, e = apply(dto.UpdateServerRequest{ListenerRevision: 2, Protocols: []dto.Protocol{copyV}}); !errors.Is(e, node.ErrListenerConflict) {
		t.Fatal("new listener inherited the old legacy namespace", e)
	}
	ps, e = apply(dto.UpdateServerRequest{ListenerRevision: 2, Protocols: []dto.Protocol{v}})
	if e != nil || server.ListenerMode || server.ListenerRevision != 3 || ps[0].ListenerID != id {
		t.Fatal("explicit rollback", e)
	}
	v.ListenerID = ""
	ps, e = apply(dto.UpdateServerRequest{Protocols: []dto.Protocol{v}})
	if e != nil || ps[0].ListenerID != id || server.ListenerRevision != 4 {
		t.Fatal("legacy editor lost identity", e)
	}
	v.ListenerID = id
	if _, e = apply(dto.UpdateServerRequest{ListenerMode: true, ListenerRevision: 2, Protocols: []dto.Protocol{v}}); !errors.Is(e, node.ErrListenerConflict) {
		t.Fatal("stale update accepted", e)
	}
	ps, e = apply(dto.UpdateServerRequest{ListenerMode: true, ListenerRevision: 4, Protocols: []dto.Protocol{v}})
	if e != nil || ps[0].ListenerID != id || !server.ListenerMode {
		t.Fatal("reactivation lost identity", e)
	}
}

func TestActivationRejectsAmbiguousHistoricalAliases(t *testing.T) {
	stored := []node.Protocol{{Type: "hysteria"}, {Type: "hysteria2"}}
	_, err := editedProtocols(&node.Server{}, &dto.UpdateServerRequest{ListenerMode: true, Protocols: []dto.Protocol{{Type: "hysteria2"}}}, stored)
	if !errors.Is(err, node.ErrListenerConflict) {
		t.Fatalf("ambiguous historical certificate and receipt identity: %v", err)
	}
}
