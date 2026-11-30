package routes

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/perfect-panel/backend/internal/config"
	subscriptionHTTP "github.com/perfect-panel/backend/internal/module/subscription/transport/http"
)

func registerSubscribeConfigRoutes(router *server.Hertz, deps Dependencies) {
	subscribePath := deps.runtimeConfig().Subscribe.SubscribePath
	if subscribePath == "" {
		subscribePath = "/v1/subscribe/config"
	}
	subscribeDeps := subscriptionHTTP.SubscribeDeps{Service: deps.Subscription, Config: deps.subscribeConfig}
	if legacy := deps.LegacyV2Board; legacy != nil {
		// Legacy fixed-token links have no token-derived subdomain.
		legacyDeps := subscriptionHTTP.SubscribeDeps{Service: deps.Subscription, Config: func() config.SubscribeConfig {
			settings := deps.subscribeConfig()
			settings.PanDomain = false
			return settings
		}}
		const defaultV2BoardPath = "/api/v1/client/subscribe"
		handler := subscriptionHTTP.SubscribeHandler(legacyDeps)
		router.GET(legacy.SubscribePath, handler)
		if legacy.SubscribePath != defaultV2BoardPath {
			router.GET(defaultV2BoardPath, handler)
		}
		if legacy.SubscribePath != subscribePath && subscribePath != defaultV2BoardPath {
			router.GET(subscribePath, subscriptionHTTP.SubscribeHandler(subscribeDeps))
		}
	} else {
		router.GET(subscribePath, subscriptionHTTP.SubscribeHandler(subscribeDeps))
	}
	if deps.runtimeConfig().Subscribe.PanDomain {
		router.GET("/", subscriptionHTTP.PanDomainSubscribeHandler(subscribeDeps))
	}
}
