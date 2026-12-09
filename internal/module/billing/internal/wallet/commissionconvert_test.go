package wallet

import (
	"context"
	"strings"
	"sync"
	"testing"

	dto "github.com/perfect-panel/backend/internal/module/billing/contract"
	walletEntity "github.com/perfect-panel/backend/internal/module/billing/entity/wallet"
	"github.com/perfect-panel/backend/internal/module/billing/internal/billingtest"
	"github.com/perfect-panel/backend/internal/module/billing/internal/ledger"
	"github.com/perfect-panel/backend/internal/module/identity/entity/user"
	logEntity "github.com/perfect-panel/backend/internal/module/platform/entity/log"
	"github.com/perfect-panel/backend/pkg/xerr"
)

type convertFixture struct {
	h   *billingtest.Harness
	svc *Service
}

func newConvertFixture(t *testing.T) *convertFixture {
	h := billingtest.New(t)
	return &convertFixture{h: h, svc: NewService(Deps{Tx: h.Store})}
}

func (f *convertFixture) holder(t *testing.T, balance, gift, commission int64) (*user.User, context.Context) {
	t.Helper()
	u := f.h.User()
	f.h.Wallet(u.Id, balance, gift)
	if err := f.h.DB.Model(&walletEntity.Wallet{}).Where("user_id = ?", u.Id).Update("commission", commission).Error; err != nil {
		t.Fatal(err)
	}
	return u, billingtest.UserContext(u)
}

func (f *convertFixture) commissionLogs(t *testing.T, userID int64) []logEntity.Commission {
	t.Helper()
	var out []logEntity.Commission
	for _, entry := range f.h.Logs(logEntity.TypeCommission, userID) {
		var c logEntity.Commission
		if err := c.Unmarshal([]byte(entry.Content)); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func assertConvertCode(t *testing.T, err error, want uint32) {
	t.Helper()
	if got := xerr.CodeOf(err); err == nil || got != want {
		t.Fatalf("error = %v (code %d), want code %d", err, got, want)
	}
}

func TestCommissionConvertMovesCommissionToGiftCredit(t *testing.T) {
	f := newConvertFixture(t)
	u, ctx := f.holder(t, 500, 200, 3000)

	resp, err := f.svc.CommissionConvert(ctx, &dto.CommissionConvertRequest{Amount: 1200})
	if err != nil {
		t.Fatalf("CommissionConvert: %v", err)
	}
	if !strings.HasPrefix(resp.ConvertNo, "CV") || resp.Amount != 1200 || resp.Commission != 1800 || resp.GiftAmount != 1400 {
		t.Fatalf("response = %+v", resp)
	}
	w := f.h.ReloadWallet(u.Id)
	if w.Commission != 1800 || w.GiftAmount != 1400 || w.Balance != 500 {
		t.Fatalf("wallet = %+v, want commission 1800, gift 1400, balance 500", w)
	}

	commissions := f.commissionLogs(t, u.Id)
	if len(commissions) != 1 {
		t.Fatalf("commission logs = %d, want 1", len(commissions))
	}
	c := commissions[0]
	if c.Type != logEntity.CommissionTypeConvertGift || c.Amount != -1200 || c.Balance != 1800 || c.OrderNo != resp.ConvertNo {
		t.Fatalf("commission log = %+v", c)
	}
	gifts := f.h.GiftLogs(u.Id)
	if len(gifts) != 1 {
		t.Fatalf("gift logs = %d, want 1", len(gifts))
	}
	g := gifts[0]
	if g.Type != logEntity.GiftTypeIncrease || g.Amount != 1200 || g.Balance != 1400 || g.OrderNo != resp.ConvertNo || g.Remark != ledger.RemarkCommissionConversion {
		t.Fatalf("gift log = %+v", g)
	}
	if len(f.h.BalanceLogs(u.Id)) != 0 {
		t.Fatal("a conversion wrote a balance log")
	}
}

func TestCommissionConvertOfTheWholeCommission(t *testing.T) {
	f := newConvertFixture(t)
	u, ctx := f.holder(t, 0, 0, 700)

	if _, err := f.svc.CommissionConvert(ctx, &dto.CommissionConvertRequest{Amount: 700}); err != nil {
		t.Fatalf("CommissionConvert: %v", err)
	}
	if w := f.h.ReloadWallet(u.Id); w.Commission != 0 || w.GiftAmount != 700 {
		t.Fatalf("wallet = %+v", w)
	}
}

func TestCommissionConvertRejectsMoreThanTheCommission(t *testing.T) {
	f := newConvertFixture(t)
	u, ctx := f.holder(t, 9000, 100, 500)

	_, err := f.svc.CommissionConvert(ctx, &dto.CommissionConvertRequest{Amount: 501})
	assertConvertCode(t, err, xerr.UserCommissionNotEnough)
	if w := f.h.ReloadWallet(u.Id); w.Commission != 500 || w.GiftAmount != 100 || w.Balance != 9000 {
		t.Fatalf("a refused conversion changed the wallet: %+v", w)
	}
	if len(f.commissionLogs(t, u.Id)) != 0 || len(f.h.GiftLogs(u.Id)) != 0 {
		t.Fatal("a refused conversion wrote a log")
	}
}

func TestCommissionConvertWithoutAWallet(t *testing.T) {
	f := newConvertFixture(t)
	u := f.h.User()

	_, err := f.svc.CommissionConvert(billingtest.UserContext(u), &dto.CommissionConvertRequest{Amount: 1})
	assertConvertCode(t, err, xerr.UserCommissionNotEnough)
}

func TestCommissionConvertRejectsANonPositiveAmount(t *testing.T) {
	f := newConvertFixture(t)
	u, ctx := f.holder(t, 0, 0, 500)

	for _, amount := range []int64{0, -100} {
		_, err := f.svc.CommissionConvert(ctx, &dto.CommissionConvertRequest{Amount: amount})
		assertConvertCode(t, err, xerr.InvalidParams)
	}
	if w := f.h.ReloadWallet(u.Id); w.Commission != 500 || w.GiftAmount != 0 {
		t.Fatalf("wallet = %+v", w)
	}
}

func TestCommissionConvertRequiresAUser(t *testing.T) {
	f := newConvertFixture(t)
	_, err := f.svc.CommissionConvert(context.Background(), &dto.CommissionConvertRequest{Amount: 1})
	assertConvertCode(t, err, xerr.InvalidAccess)
}

func TestConcurrentCommissionConvertsNeverOverdraw(t *testing.T) {
	f := newConvertFixture(t)
	u, ctx := f.holder(t, 0, 0, 1000)

	var wg sync.WaitGroup
	results := make([]error, 5)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = f.svc.CommissionConvert(ctx, &dto.CommissionConvertRequest{Amount: 300})
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
		}
	}
	w := f.h.ReloadWallet(u.Id)
	if succeeded != 3 || w.Commission != 100 || w.GiftAmount != 900 {
		t.Fatalf("succeeded = %d, wallet = %+v; want 3 conversions leaving commission 100, gift 900", succeeded, w)
	}
	if len(f.commissionLogs(t, u.Id)) != 3 || len(f.h.GiftLogs(u.Id)) != 3 {
		t.Fatal("the logs do not match the conversions that succeeded")
	}
}
