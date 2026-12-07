package main

import (
	// The Docker image is built from scratch and ships the Asia/Shanghai
	// zone file only, so the binary carries the zone database itself for
	// every other AppLocation. The time package consults the embedded copy
	// after the system directories, so a system database still wins where
	// one exists.
	_ "time/tzdata"

	"github.com/perfect-panel/backend/cmd"
)

// @title PPanel API
// @version 1.0
// @description HTTP API for PPanel's Hertz server. Native application errors are returned in the response code and message fields. The v2board endpoints require Legacy.Mode=v2board and use legacy HTTP statuses and response bodies. Legacy node endpoints also require a migrated node token.
// @accept json
// @produce json
// @schemes http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @securityDefinitions.apikey V2BoardAuthData
// @in query
// @name auth_data
// @description Session credential from legacy login or registration. A POST may also send auth_data with the request fields. This value takes precedence over the Authorization header.
// @securityDefinitions.apikey V2BoardNodeToken
// @in query
// @name token
// @description Original V2Board node token configured during migration.
// @securityDefinitions.apikey NodeSecret
// @in query
// @name secret_key
// @securityDefinitions.apikey TelegramSecret
// @in header
// @name X-Telegram-Bot-Api-Secret-Token
func main() {
	cmd.Execute()
}
