package wallet

import (
	"context"
	"math"

	dto "github.com/perfect-panel/backend/internal/module/billing/contract"
	"github.com/perfect-panel/backend/internal/module/billing/entity/order"
	"github.com/perfect-panel/backend/internal/module/billing/internal/ledger"
	"github.com/perfect-panel/backend/internal/module/identity/entity/user"
	"github.com/perfect-panel/backend/internal/module/platform/entity/log"
	"github.com/perfect-panel/backend/internal/repository"
	"github.com/perfect-panel/backend/pkg/logger"
	"github.com/perfect-panel/backend/pkg/timeutil"
	"github.com/perfect-panel/backend/pkg/xerr"
)

const commissionConvertPrefix = "CV"

func (s *Service) CommissionConvert(ctx context.Context, req *dto.CommissionConvertRequest) (*dto.CommissionConvertResponse, error) {
	u, ok := user.FromContext(ctx)
	if !ok {
		logger.WithContext(ctx).Error("current user is not found in context")
		return nil, xerr.Errorf(xerr.InvalidAccess, "Invalid Access")
	}
	if req.Amount <= 0 {
		return nil, xerr.Errorf(xerr.InvalidParams, "convert amount must be positive")
	}

	resp := &dto.CommissionConvertResponse{
		ConvertNo: commissionConvertPrefix + order.GenerateTradeNo(),
		Amount:    req.Amount,
	}
	err := s.deps.Tx.InBillingTx(ctx, func(store repository.BillingStore) error {
		w, err := store.Wallet().FindOneForUpdate(ctx, u.Id)
		if err != nil {
			return err
		}
		if w.Commission < req.Amount {
			return xerr.Errorf(xerr.UserCommissionNotEnough, "User %d has insufficient commission balance", u.Id)
		}
		if w.GiftAmount > math.MaxInt64-req.Amount {
			return xerr.Errorf(xerr.InvalidParams, "gift amount of user %d would overflow", u.Id)
		}
		w.Commission -= req.Amount
		w.GiftAmount += req.Amount
		if err := store.Wallet().UpdateCommission(ctx, w); err != nil {
			return xerr.Wrapf(err, xerr.DatabaseUpdateError, "update commission of user %d", u.Id)
		}
		if err := store.Wallet().UpdateBalanceFields(ctx, w); err != nil {
			return xerr.Wrapf(err, xerr.DatabaseUpdateError, "update gift amount of user %d", u.Id)
		}

		now := timeutil.Now()
		content, err := (&log.Commission{
			Type:      log.CommissionTypeConvertGift,
			Amount:    -req.Amount,
			OrderNo:   resp.ConvertNo,
			Balance:   w.Commission,
			Timestamp: now.UnixMilli(),
		}).Marshal()
		if err != nil {
			return err
		}
		if err := store.Log().Insert(ctx, &log.SystemLog{
			Type:      log.TypeCommission.Uint8(),
			Date:      now.Format("2006-01-02"),
			ObjectID:  u.Id,
			Content:   string(content),
			CreatedAt: now,
		}); err != nil {
			return xerr.Wrapf(err, xerr.DatabaseInsertError, "create commission log of user %d", u.Id)
		}
		if err := ledger.CreditGift(ctx, store.Log(), ledger.Gift{
			UserID: u.Id, OrderNo: resp.ConvertNo, Amount: req.Amount, Balance: w.GiftAmount, Remark: ledger.RemarkCommissionConversion,
		}); err != nil {
			return xerr.Wrapf(err, xerr.DatabaseInsertError, "create gift log of user %d", u.Id)
		}
		resp.Commission, resp.GiftAmount = w.Commission, w.GiftAmount
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}
