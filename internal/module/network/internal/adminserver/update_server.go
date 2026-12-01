package adminserver

import (
	"context"
	"fmt"
	"strings"

	"uuid"

	dto "github.com/perfect-panel/backend/internal/module/network/contract"
	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"github.com/perfect-panel/backend/internal/module/network/internal/geolocation"
	"github.com/perfect-panel/backend/internal/module/network/internal/protocolmap"
	"github.com/perfect-panel/backend/pkg/logger"
	"github.com/perfect-panel/backend/pkg/xerr"
)

// UpdateServer stores a server's settings and protocols and drops its
// node-facing caches. A protocol keeps the stored values of the fields the
// request left out, and its stored keys unless new ones are given.
func (s *Service) UpdateServer(ctx context.Context, req *dto.UpdateServerRequest) error {
	log := logger.WithContext(ctx)
	nodeStore := s.deps.Store.Node()
	data, err := nodeStore.FindOneServer(ctx, req.Id)
	if err != nil {
		log.Errorf("[UpdateServer] FindOneServer Error: %v", err.Error())
		return xerr.Wrapf(err, xerr.DatabaseQueryError, "find server error: %v", err.Error())
	}
	data.Name = req.Name
	data.Country = req.Country
	data.City = req.City
	if req.Address != data.Address {
		// A new address is located again: the lookup's country and city
		// replace the submitted ones unless it fails.
		result, err := geolocation.GetRegionByIp(ctx, req.Address)
		if err != nil {
			log.Errorf("[UpdateServer] GetRegionByIp Error: %v", err.Error())
		} else {
			data.City = result.City
			data.Country = result.Country
		}
		data.Address = req.Address
	}
	existingProtocols, err := data.UnmarshalProtocols()
	if err != nil {
		log.Errorf("[UpdateServer] Unmarshal Protocols Error: %v", err.Error())
		return fmt.Errorf("protocols unmarshal error: %w: %w", err, xerr.NewErrCodeMsg(xerr.InvalidParams, "protocols unmarshal error"))
	}
	protocols, err := editedProtocols(data, req, existingProtocols)
	if err != nil {
		return err
	}
	if err := data.MarshalProtocols(protocols); err != nil {
		log.Errorf("[UpdateServer] Marshal Protocols Error: %v", err.Error())
		return fmt.Errorf("protocols marshal error: %w: %w", err, xerr.NewErrCodeMsg(xerr.InvalidParams, "protocols marshal error"))
	}

	if err := nodeStore.UpdateServer(ctx, data); err != nil {
		log.Errorf("[UpdateServer] UpdateServer Error: %v", err.Error())
		return xerr.Wrapf(err, xerr.DatabaseUpdateError, "update server error: %v", err.Error())
	}

	return nodeStore.ClearServerCache(ctx, req.Id)
}

func editedProtocols(server *node.Server, req *dto.UpdateServerRequest, stored []node.Protocol) ([]node.Protocol, error) {
	if (server.ListenerMode || req.ListenerMode || req.ListenerRevision != 0) && req.ListenerRevision != server.ListenerRevision {
		return nil, node.ErrListenerConflict
	}
	activating := req.ListenerMode && server.ListenerRevision == 0
	reverting := server.ListenerMode && !req.ListenerMode
	managed := server.ListenerRevision > 0
	byType := protocolLookup(stored)
	if activating && len(byType) != len(stored) {
		return nil, fmt.Errorf("%w: resolve duplicate legacy protocol aliases before activating listener IDs", node.ErrListenerConflict)
	}
	byID := make(map[string]node.Protocol, len(stored))
	for _, p := range stored {
		byID[p.ListenerID] = p
	}
	seen := map[string]bool{}
	next := make([]node.Protocol, 0, len(req.Protocols))
	for index, item := range req.Protocols {
		typ := normalizedProtocolType(item.Type)
		if activating && seen[typ] {
			return nil, fmt.Errorf("%w: enable instance mode before adding a second %s", node.ErrListenerConflict, typ)
		}
		seen[typ] = true
		previous, ok := byType[typ]
		if managed && (req.ListenerMode || reverting || item.ListenerID != "") {
			previous, ok = byID[item.ListenerID]
		}
		if item.ListenerID != "" && (!managed || !ok || previous.ListenerID != item.ListenerID || normalizedProtocolType(previous.Type) != typ) {
			return nil, node.ErrListenerConflict
		}
		if reverting && (!ok || previous.CertificateSlot != typ) {
			return nil, fmt.Errorf("%w: only original type slots can return to legacy mode", node.ErrListenerConflict)
		}
		var old *node.Protocol
		if ok {
			old = &previous
		}
		p, err := editedProtocol(item, old, protocolFieldSetAt(req.ProtocolFieldSets, index), managed || req.ListenerMode, !req.ListenerMode || (activating && ok))
		if err != nil {
			return nil, err
		}
		next = append(next, p)
	}
	original := server.Protocols
	server.ExpectedProtocols = &original
	server.ListenerMode = req.ListenerMode
	if managed || req.ListenerMode {
		server.ListenerRevision++
	}
	return next, nil
}

func editedProtocol(item dto.Protocol, old *node.Protocol, fields map[string]struct{}, managed, legacySlots bool) (node.Protocol, error) {
	p, err := protocolmap.FromDTO(item)
	if err != nil {
		return p, err
	}
	var existing []node.Protocol
	if old != nil {
		existing = []node.Protocol{*old}
		p, err = mergeMissingProtocolFields(p, *old, fields)
		if err != nil {
			return p, fmt.Errorf("merge protocol: %w", err)
		}
	}
	// Storage identity and the pin are exclusively server-owned.
	p.ListenerID, p.CertificateSlot, p.CertPinSHA256 = "", "", ""
	if old != nil {
		p.ListenerID, p.CertificateSlot, p.CertPinSHA256 = old.ListenerID, old.CertificateSlot, old.CertPinSHA256
	}
	if managed && p.ListenerID == "" {
		p.ListenerID = uuid.NewV4().String()
		p.CertificateSlot = p.ListenerID
		if legacySlots {
			p.CertificateSlot = node.CanonicalType(p.Type)
		}
	}
	ensureGeneratedProtocolKey(&p, protocolKeyLookup(existing))
	ensureShadowsocks2022ServerKey(&p, serverKeyLookup(existing))
	if err := ensureRealityProtocolKey(&p, realityProtocolKeyLookup(existing)); err != nil {
		return p, err
	}
	ensureRealityProtocolDefaults(&p)
	p, err = node.NormalizeProtocolForStorage(p)
	if err != nil {
		return p, xerr.Wrapf(err, xerr.InvalidParams, "invalid protocol: %v", err)
	}
	if old != nil && (!strings.EqualFold(strings.TrimSpace(p.SNI), strings.TrimSpace(old.SNI)) || !strings.EqualFold(p.CertMode, old.CertMode)) {
		p.CertPinSHA256 = ""
	}
	return p, nil
}
