package user

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/perfect-panel/backend/internal/module/billing"
	dto "github.com/perfect-panel/backend/internal/module/billing/contract"
	"github.com/perfect-panel/backend/internal/transport/http/validation"
	"github.com/perfect-panel/backend/pkg/httpx"
)

// CommissionConvertHandler documents Commission Convert.
//
// @Summary Convert commission to gift credit
// @Tags user
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CommissionConvertRequest true "Request parameters"
// @Success 200 {object} httpx.ResponseSuccessBean{data=dto.CommissionConvertResponse}
// @Router /v1/public/user/commission_convert [post]
func CommissionConvertHandler(service billing.Service) app.HandlerFunc {
	return func(c context.Context, ctx *app.RequestContext) {
		var req dto.CommissionConvertRequest
		if err := httpx.ShouldBind(ctx, &req); err != nil {
			httpx.ParamErrorResult(ctx, err)
			return
		}
		if err := validation.Validate(&req); err != nil {
			httpx.ParamErrorResult(ctx, err)
			return
		}
		resp, err := service.CommissionConvert(c, &req)
		httpx.HttpResult(ctx, resp, err)
	}
}
