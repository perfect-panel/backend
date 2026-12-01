package v2board

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/perfect-panel/backend/internal/infra/rediskeys"
	dto "github.com/perfect-panel/backend/internal/module/billing/contract"
	account "github.com/perfect-panel/backend/internal/module/identity/entity/user"
	"github.com/redis/go-redis/v9"
)

type checkoutProbe struct {
	started chan struct{}
	finish  chan struct{}
}

func (p *checkoutProbe) OwnOrderNumberByKey(context.Context, string) (string, error) { return "", nil }
func (p *checkoutProbe) LegacyCheckout(ctx context.Context, _ *dto.V2CreateOrderRequest, _ string) (*dto.V2OrderResponse, error) {
	select {
	case p.started <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-p.finish:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return nil, errors.New("payment method unavailable")
}

func TestLegacyDraftLifecycle(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rediskeys.New("example").Install(client)
	ctx, cancel := context.WithTimeout(account.NewContext(t.Context(), &account.User{Id: 17}), 10*time.Second)
	defer cancel()
	probe := &checkoutProbe{make(chan struct{}), make(chan struct{})}
	s := server{billing: probe, drafts: draftStore{client}, now: time.Now}
	saved, err := s.orderSave(ctx, &request{in: map[string]string{"deposit_amount": "10000"}})
	if err != nil {
		t.Fatal(err)
	}
	req := &request{in: map[string]string{"trade_no": saved["data"].(string), "method": "1"}}
	d, ok := parseDraft(req.in["trade_no"])
	if !ok {
		t.Fatal("invalid draft")
	}
	key, err := d.key(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !mini.Exists("example:" + draftKey(key)) {
		t.Fatal("draft was not issued under the project prefix")
	}
	result := make(chan error, 1)
	go func() { _, e := s.orderCheckout(ctx, req); result <- e }()
	select {
	case <-probe.started:
	case <-ctx.Done():
		t.Fatal("checkout never started")
	}
	var conflict *apiError
	if _, err = s.orderCancel(ctx, req); !errors.As(err, &conflict) || conflict.code != http.StatusConflict {
		t.Fatalf("cancel during checkout: %v", err)
	}
	close(probe.finish)
	if err = <-result; err == nil {
		t.Fatal("expected failed payment")
	}
	if _, err = s.orderCancel(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err = s.orderCancel(ctx, req); err != nil {
		t.Fatalf("repeat cancel: %v", err)
	}
	status, err := s.orderCheck(ctx, req)
	if err != nil || status["data"] != 2 {
		t.Fatalf("cancelled order status %v: %v", status, err)
	}
	if _, err = s.orderCheckout(ctx, req); !errors.As(err, &conflict) || conflict.code != http.StatusConflict {
		t.Fatalf("checkout after cancellation: %v", err)
	}
	if mini.Exists("example:" + draftKey(key)) {
		t.Fatal("checkout resurrected cancelled draft")
	}
}

func TestExpiredDraftCannotBeRedeemed(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	defer func() { _ = client.Close() }()
	store := draftStore{client}
	ctx := t.Context()
	if err := store.issue(ctx, "example"); err != nil {
		t.Fatal(err)
	}
	if err := store.begin(ctx, "example"); err != nil {
		t.Fatal(err)
	}
	mini.FastForward(time.Duration(draftLife) * time.Second)
	store.finish(ctx, "example")
	if err := store.begin(ctx, "example"); err == nil {
		t.Fatal("expired draft became payable again")
	}
}
