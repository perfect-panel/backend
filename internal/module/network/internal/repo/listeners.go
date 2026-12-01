package repo

import (
	"context"
	"fmt"

	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep the accounting identity after removal. Only the fee and historical
// ownership of subscriptions are retained, never listener passwords or keys.
func (m *nodeRepo) ListenerAccount(ctx context.Context, server int64, id string, revision int64) (*node.ListenerAccount, error) {
	var a node.ListenerAccount
	err := m.DB.WithContext(ctx).Where("server_id = ? AND listener_id = ? AND revision = ?", server, id, revision).Take(&a).Error
	return &a, err
}
func (m *nodeRepo) RememberListenerGrants(ctx context.Context, rows []node.ListenerGrant) error {
	if len(rows) == 0 {
		return nil
	}
	return m.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, 200).Error
}
func (m *nodeRepo) ListenerOwners(ctx context.Context, server int64, id string, revision int64, sids []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(sids))
	for len(sids) > 0 {
		n := min(500, len(sids))
		var rows []node.ListenerGrant
		if err := m.DB.WithContext(ctx).Where("server_id = ? AND listener_id = ? AND revision = ? AND subscribe_id IN ?", server, id, revision, sids[:n]).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, v := range rows {
			out[v.SubscribeID] = v.UserID
		}
		sids = sids[n:]
	}
	return out, nil
}

func lockServer(tx *gorm.DB, id int64) (*node.Server, error) {
	var s node.Server
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, id).Error
	return &s, err
}
func syncListeners(tx *gorm.DB, s, previous *node.Server) error {
	if s.ListenerRevision == 0 {
		return nil
	}
	list, err := s.UnmarshalProtocols()
	if err != nil {
		return err
	}
	legacy := map[string]bool{}
	if previous != nil && previous.ListenerRevision == 0 {
		old, err := previous.UnmarshalProtocols()
		if err != nil {
			return err
		}
		for _, p := range old {
			legacy[node.CanonicalType(p.Type)] = true
		}
	}
	namespaces := map[string]string{}
	if previous != nil && previous.ListenerRevision > 0 {
		var accounts []node.ListenerAccount
		if err := tx.Select("listener_id", "receipt_scope").Where("server_id = ? AND revision = ?", s.Id, previous.ListenerRevision).Find(&accounts).Error; err != nil {
			return err
		}
		for _, a := range accounts {
			namespaces[a.ListenerID] = a.ReceiptScope
		}
	}
	var newIDs []string
	for _, p := range list {
		if namespaces[p.ListenerID] == "" {
			newIDs = append(newIDs, p.ListenerID)
		}
	}
	if len(newIDs) > 0 {
		var reused int64
		if err := tx.Model(&node.ListenerAccount{}).Where("server_id = ? AND listener_id IN ?", s.Id, newIDs).Limit(1).Count(&reused).Error; err != nil {
			return err
		}
		if reused != 0 {
			return fmt.Errorf("%w: retired listener identity cannot be reused", node.ErrListenerConflict)
		}
	}
	live := make(map[string]node.Protocol, len(list))
	byType := make(map[string][]node.Protocol)
	for _, p := range list {
		live[p.ListenerID] = p
		byType[p.Type] = append(byType[p.Type], p)
		scope := p.ListenerID
		if ns := namespaces[p.ListenerID]; ns != "" {
			scope = ns
		} else if legacy[p.Type] || !s.ListenerMode {
			scope = p.Type
			// A v1 agent supplies only the type. An earlier listener may still
			// replay receipts under that name after an explicit rollback.
			var used int64
			if err := tx.Model(&node.ListenerAccount{}).Where("server_id = ? AND receipt_scope = ?", s.Id, scope).Limit(1).Count(&used).Error; err != nil {
				return err
			}
			if used != 0 {
				return fmt.Errorf("%w: retired %s already owns the legacy receipt scope; add the replacement in instance mode", node.ErrListenerConflict, scope)
			}
		}
		a := node.ListenerAccount{Revision: s.ListenerRevision, ServerID: s.Id, ListenerID: p.ListenerID, Protocol: p.Type, Ratio: p.Ratio, ReceiptScope: scope}
		if err := tx.Create(&a).Error; err != nil {
			return err
		}
	}
	return bindSubscriptionNodes(tx, s.Id, live, byType)
}

// Bind pre-existing node rows once on activation; refuse any edit that would
// orphan a bound row. The caller holds the server lock for the entire operation.
func bindSubscriptionNodes(tx *gorm.DB, serverID int64, live map[string]node.Protocol, byType map[string][]node.Protocol) error {
	var bound []node.Node
	if err := tx.Where("server_id = ?", serverID).Find(&bound).Error; err != nil {
		return err
	}
	for _, n := range bound {
		if n.ListenerID == "" {
			candidates := byType[node.CanonicalType(n.Protocol)]
			if len(candidates) != 1 {
				return fmt.Errorf("%w: node %d needs an unambiguous listener", node.ErrListenerConflict, n.Id)
			}
			if err := tx.Model(&node.Node{}).Where("id = ?", n.Id).UpdateColumns(map[string]any{"listener_id": candidates[0].ListenerID, "protocol": candidates[0].Type}).Error; err != nil {
				return err
			}
		} else if p, ok := live[n.ListenerID]; !ok || !node.MatchListener(p, &n) {
			return fmt.Errorf("%w: node %d still references listener %s", node.ErrListenerConflict, n.Id, n.ListenerID)
		}
	}
	return nil
}
func validateBinding(server *node.Server, n *node.Node) error {
	if server.ListenerRevision == 0 && n.ListenerID == "" {
		return nil
	}
	list, err := server.UnmarshalProtocols()
	if err != nil {
		return err
	}
	for _, p := range list {
		if !server.ListenerMode && n.ListenerID == "" && node.CanonicalType(n.Protocol) == p.Type {
			n.ListenerID = p.ListenerID
		}
		if n.ListenerID != "" && n.ListenerID == p.ListenerID && (n.Protocol == "" || node.MatchListener(p, n)) {
			n.Protocol = p.Type
			return nil
		}
	}
	return node.ErrListenerConflict
}
