package server

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/perfect-panel/backend/internal/module/network"
	dto "github.com/perfect-panel/backend/internal/module/network/contract"
)

// ListenerGetServerConfigHandler serves the negotiated node API.
//
// @Summary Get server config
// @Tags node
// @Accept json
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request query dto.GetServerConfigRequest false "Request parameters"
// @Success 200 {object} httpx.ResponseSuccessBean{data=dto.QueryServerConfigResponse}
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/config [get]
func ListenerGetServerConfigHandler(service network.Service) app.HandlerFunc {
	return func(c context.Context, ctx *app.RequestContext) {
		common, err := serverCommonRequest(ctx)
		if err != nil {
			writeParamError(ctx, err)
			return
		}
		writeProtocolConfig(c, ctx, service, dto.QueryServerConfigRequest{ServerID: common.ServerId, ListenerID: common.ListenerID, ConfigRevision: common.ConfigRevision, ListenerCapable: true})
	}
}

// ListenerGetServerUserListHandler serves the negotiated node API.
//
// @Summary Get user list
// @Tags node
// @Accept json
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request query dto.GetServerUserListRequest false "Request parameters"
// @Success 200 {object} dto.GetServerUserListResponse
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/users [get]
func ListenerGetServerUserListHandler(service network.Service) app.HandlerFunc {
	return GetServerUserListHandler(service)
}

// ListenerPushOnlineUsersHandler serves the negotiated node API.
//
// @Summary Push online users
// @Tags node
// @Accept json,application/protobuf
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request body dto.OnlineUsersRequest true "Request parameters"
// @Success 200 {object} httpx.ResponseSuccessBean
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/online [post]
func ListenerPushOnlineUsersHandler(service network.Service) app.HandlerFunc {
	return PushOnlineUsersHandler(service)
}

// ListenerServerPushUserTrafficHandler serves the negotiated node API.
//
// @Summary Push user Traffic
// @Tags node
// @Accept json,application/protobuf
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param Idempotency-Key header string true "Stable ID of this immutable traffic batch, reused on retry"
// @Param request body dto.ServerPushUserTrafficRequest true "Request parameters"
// @Success 200 {object} httpx.ResponseSuccessBean
// @Failure 409 {object} httpx.ResponseSuccessBean "Batch ID reused with different traffic"
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/traffic [post]
func ListenerServerPushUserTrafficHandler(service network.Service) app.HandlerFunc {
	return ServerPushUserTrafficHandler(service)
}

// ListenerGetServerAliveListHandler serves the negotiated node API.
//
// @Summary Get online device counts
// @Tags node
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request query dto.GetServerUserListRequest false "Server scope"
// @Success 200 {object} dto.GetServerAliveListResponse
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/alivelist [get]
func ListenerGetServerAliveListHandler(service network.Service) app.HandlerFunc {
	return GetServerAliveListHandler(service)
}

// ListenerClaimServerDeviceHandler serves the negotiated node API.
//
// @Summary Claim an online device slot
// @Tags node
// @Accept json,application/protobuf
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request body dto.ClaimServerDeviceRequest true "Device claim"
// @Success 200 {object} dto.ClaimServerDeviceResponse
// @Param server_id path integer true "Server ID"
// @Param listener_id path string true "Listener ID"
// @Param X-PPanel-Listener-Revision header integer true "Applied listener configuration revision"
// @Router /v2/server/{server_id}/listeners/{listener_id}/device [post]
func ListenerClaimServerDeviceHandler(service network.Service) app.HandlerFunc {
	return ClaimServerDeviceHandler(service)
}

// ListenerServerPushStatusHandler serves the negotiated node API.
//
// @Summary Push server status
// @Tags node
// @Accept json,application/protobuf
// @Produce json,application/protobuf
// @Security NodeSecret
// @Param request body dto.ServerPushStatusRequest true "Request parameters"
// @Success 200 {object} httpx.ResponseSuccessBean
// @Param server_id path integer true "Server ID"
// @Router /v2/server/{server_id}/status [post]
func ListenerServerPushStatusHandler(service network.Service) app.HandlerFunc {
	return ServerPushStatusHandler(service)
}
