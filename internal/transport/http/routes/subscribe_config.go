package routes

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/perfect-panel/backend/internal/config"
	subscriptionHTTP "github.com/perfect-panel/backend/internal/module/subscription/transport/http"
)

// @Summary Download a legacy V2Board subscription
// @Description Fixed client URL when Legacy.Mode=v2board. The configured legacy subscription path is also registered as an alias. Supply the original subscription token in the query or token header; the header takes precedence.
// @Tags v2board
// @Produce plain,octet-stream
// @Param token query string false "Legacy subscription token, required unless supplied in the token header"
// @Param token header string false "Alternative subscription token"
// @Param flag query string false "Optional flag passed to the selected client template"
// @Param type query string false "Optional type passed to the selected client template"
// @Param User-Agent header string false "User agent used for client template selection"
// @Success 200 {string} string "Rendered subscription"
// @Header 200 {string} subscription-userinfo "Subscription traffic and expiry metadata"
// @Failure 403 {string} string "Access denied"
// @Failure 429 {string} string "Fetch limit exceeded"
// @Failure 500 {string} string "Subscription unavailable"
// @Router /api/v1/client/subscribe [get]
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
