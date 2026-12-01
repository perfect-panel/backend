package serverapi

import (
	"context"
	"errors"

	dto "github.com/perfect-panel/backend/internal/module/network/contract"
	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"gorm.io/gorm"
)

func (s *Service) ResolveListener(ctx context.Context, r dto.ServerCommon, traffic bool) (dto.ServerCommon, error) {
	if r.ServerId <= 0 && r.ListenerID == "" {
		return r, nil
	}
	server, err := s.deps.Servers.FindOneServer(ctx, r.ServerId)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return r, node.ErrListenerMissing
	}
	if err != nil {
		return r, err
	}
	if r.ListenerID == "" {
		if server.ListenerMode {
			return r, node.ErrListenerConflict
		}
		return r, nil
	}
	if !node.ValidListenerID(r.ListenerID) {
		return r, node.ErrInvalidListener
	}
	if r.ConfigRevision <= 0 {
		return r, node.ErrInvalidListener
	}
	if traffic {
		account, err := s.deps.Listeners.ListenerAccount(ctx, r.ServerId, r.ListenerID, r.ConfigRevision)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return r, node.ErrListenerMissing
		}
		if err != nil {
			return r, err
		}
		if r.Protocol != "" && node.CanonicalType(r.Protocol) != account.Protocol {
			return r, node.ErrInvalidListener
		}
		r.Protocol = account.Protocol
		return r, nil
	}
	if !server.ListenerMode || r.ConfigRevision != server.ListenerRevision {
		return r, node.ErrListenerConflict
	}
	protocols, err := server.UnmarshalProtocols()
	if err != nil {
		return r, err
	}
	for _, p := range protocols {
		if p.ListenerID == r.ListenerID && p.Enable {
			if r.Protocol != "" && node.CanonicalType(r.Protocol) != p.Type {
				return r, node.ErrInvalidListener
			}
			r.Protocol = p.Type
			return r, nil
		}
	}
	return r, node.ErrListenerMissing
}
