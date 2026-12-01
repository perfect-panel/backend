package trafficagg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"time"

	"github.com/perfect-panel/backend/internal/module/network/entity/node"
	"github.com/perfect-panel/backend/internal/module/platform/entity/inbox"
)

type ReportStore interface {
	CheckTrafficReceipt(context.Context, string, string) (bool, error)
	AdmitTrafficReport(context.Context, *inbox.TrafficReport) error
	PendingTrafficReports(context.Context, int64, time.Time, int) ([]inbox.TrafficReport, error)
}

var ErrInvalidReportID = errors.New("invalid traffic report ID")

var reportIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// AdmitIdentified persists the actual charged deltas before acknowledging.
// The repository's unique key is independent of encoding, panel replica,
// wall-clock minute and Redis retention.
func (a *Aggregator) AdmitIdentified(ctx context.Context, server *node.Server, protocol, id string, logs []UserTraffic, now time.Time) error {
	if a == nil || a.deps.Reports == nil || server == nil || server.Id <= 0 {
		return errors.New("traffic report storage unavailable")
	}
	receipt, err := newReceipt(server.Id, node.CanonicalType(protocol), id, logs, now)
	if err != nil {
		return err
	}
	known, err := a.knownReceipt(ctx, receipt, server.Id, node.CanonicalType(protocol), id)
	if err != nil || known {
		return err
	}
	deltas, err := a.admittedDeltas(ctx, server, protocol, logs, now)
	if err != nil {
		return err
	}
	// Freeze account ownership along with the rate. A deferred log retry
	// must still attribute already-billed traffic after a subscription is removed.
	deltas, err = a.attribute(ctx, deltas)
	if err != nil {
		return err
	}
	return a.persistReceipt(ctx, server.Id, receipt, deltas)
}

func newReceipt(serverID int64, scope, id string, logs []UserTraffic, now time.Time) (*inbox.TrafficReport, error) {
	if !reportIDPattern.MatchString(id) {
		return nil, ErrInvalidReportID
	}
	key := receiptKey(serverID, scope, id)
	raw, err := json.Marshal(logs)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	return &inbox.TrafficReport{Key: key, Digest: hex.EncodeToString(digest[:]), ReceivedAt: now}, nil
}

func receiptKey(serverID int64, scope, id string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", serverID, scope, id)))
	return hex.EncodeToString(sum[:])
}

// Older panels keyed receipts by the wire spelling, before protocol names
// were canonicalized. Only a legacy scope may claim such a receipt.
func (a *Aggregator) knownReceipt(ctx context.Context, r *inbox.TrafficReport, serverID int64, scope, id string) (bool, error) {
	known, err := a.deps.Reports.CheckTrafficReceipt(ctx, r.Key, r.Digest)
	if known || err != nil {
		return known, err
	}
	for _, alias := range node.ProtocolNames(scope)[1:] {
		known, err = a.deps.Reports.CheckTrafficReceipt(ctx, receiptKey(serverID, alias, id), r.Digest)
		if known || err != nil {
			return known, err
		}
	}
	return false, nil
}

func (a *Aggregator) persistReceipt(ctx context.Context, serverID int64, r *inbox.TrafficReport, deltas []trafficDelta) error {
	r.Completed = len(deltas) == 0
	if !r.Completed {
		data, err := json.Marshal(deltas)
		if err != nil {
			return err
		}
		r.Payload = data
	}
	if err := a.RecordServerReport(ctx, serverID, r.ReceivedAt); err != nil {
		return err
	}
	return a.deps.Reports.AdmitTrafficReport(ctx, r)
}

func (a *Aggregator) flushIdentified(ctx context.Context, through time.Time) error {
	if a.deps.Reports == nil {
		return nil
	}
	var firstFailure error
	failed := 0
	var after int64
	for {
		const page = 64
		rows, err := a.deps.Reports.PendingTrafficReports(ctx, after, through, page)
		if err != nil {
			return errors.Join(firstFailure, err)
		}
		for _, r := range rows {
			after = r.ID
			var deltas []trafficDelta
			err := json.Unmarshal(r.Payload, &deltas)
			if err == nil {
				err = a.persistDeltas(ctx, inbox.NodeTrafficReportPrefix+r.Key, bucketMinute(r.ReceivedAt), deltas)
			}
			if err != nil {
				failed++
				if firstFailure == nil {
					firstFailure = fmt.Errorf("traffic report %d: %w", r.ID, err)
				}
			}
		}
		if len(rows) < page {
			if failed != 0 {
				return fmt.Errorf("%d pending traffic reports failed: %w", failed, firstFailure)
			}
			return nil
		}
	}
}

// AdmitListener uses the immutable destination of the batch, including after the
// listener or its subscription-node binding has been removed. A grant exists only
// for subscriptions actually distributed by this panel.
func (a *Aggregator) AdmitListener(ctx context.Context, account *node.ListenerAccount, id string, logs []UserTraffic, now time.Time, owners func(context.Context, int64, string, int64, []int64) (map[int64]int64, error)) error {
	receipt, err := newReceipt(account.ServerID, account.ReceiptScope, id, logs, now)
	if err != nil {
		return err
	}
	known, err := a.knownReceipt(ctx, receipt, account.ServerID, account.ReceiptScope, id)
	if err != nil || known {
		return err
	}
	ids := make([]int64, 0, len(logs))
	for _, l := range logs {
		ids = append(ids, l.SID)
	}
	allowed, err := owners(ctx, account.ServerID, account.ListenerID, account.Revision, ids)
	if err != nil {
		return err
	}
	factor := float64(defaultTrafficMultiplier)
	if a.deps.Multiplier != nil {
		factor = float64(a.deps.Multiplier(now))
	}
	ratio := account.Ratio
	if ratio <= 0 {
		ratio = 1
	}
	totals := make(map[int64]int64)
	deltas := make([]trafficDelta, 0, len(logs))
	for _, l := range logs {
		total, ok := reportedTotal(l)
		owner := allowed[l.SID]
		if !ok || owner <= 0 || totals[l.SID] > MaxReportedTraffic-total {
			return errors.New("invalid or unauthorized listener traffic batch")
		}
		if total == 0 {
			continue
		}
		totals[l.SID] += total
		deltas = append(deltas, trafficDelta{ServerId: account.ServerID, SubscribeId: l.SID, UserId: owner, Upload: scaleTraffic(l.Upload, ratio, factor), Download: scaleTraffic(l.Download, ratio, factor)})
	}
	return a.persistReceipt(ctx, account.ServerID, receipt, deltas)
}
