package routes

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	serverHandler "github.com/perfect-panel/backend/internal/module/network/transport/http/server"
)

func registerServerRoutes(router *server.Hertz, deps Dependencies) {
	serverGroup := router.Group("/v1/server", serverHandler.ServerMiddleware(deps.nodeSecret), serverHandler.ListenerScope(deps.Network))
	serverGroup.GET("/config", serverHandler.GetServerConfigHandler(deps.Network))
	serverGroup.POST("/online", serverHandler.PushOnlineUsersHandler(deps.Network))
	serverGroup.POST("/push", serverHandler.ServerPushUserTrafficHandler(deps.Network))
	serverGroup.POST("/status", serverHandler.ServerPushStatusHandler(deps.Network))
	serverGroup.GET("/user", serverHandler.GetServerUserListHandler(deps.Network))
	serverGroup.GET("/alivelist", serverHandler.GetServerAliveListHandler(deps.Network))
	serverGroup.POST("/device", serverHandler.ClaimServerDeviceHandler(deps.Network))

	listeners := router.Group("/v2/server/:server_id/listeners/:listener_id", serverHandler.ServerMiddleware(deps.nodeSecret), serverHandler.ListenerScope(deps.Network))
	listeners.GET("/users", serverHandler.ListenerGetServerUserListHandler(deps.Network))
	listeners.GET("/config", serverHandler.ListenerGetServerConfigHandler(deps.Network))
	listeners.POST("/online", serverHandler.ListenerPushOnlineUsersHandler(deps.Network))
	listeners.POST("/traffic", serverHandler.ListenerServerPushUserTrafficHandler(deps.Network))
	listeners.GET("/alivelist", serverHandler.ListenerGetServerAliveListHandler(deps.Network))
	listeners.POST("/device", serverHandler.ListenerClaimServerDeviceHandler(deps.Network))
	router.POST("/v2/server/:server_id/status", serverHandler.ServerMiddleware(deps.nodeSecret), serverHandler.ListenerServerPushStatusHandler(deps.Network))
	router.GET("/v2/server/:server_id", serverHandler.QueryServerProtocolConfigHandler(deps.Network, deps.nodeSecret))
}
