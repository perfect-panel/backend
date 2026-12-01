package routes

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
	notify "github.com/perfect-panel/backend/internal/module/billing/transport/http"
)

// ValidateLegacyPath checks the actual native GET inventory when a site used
// a custom subscription URL under a PPanel namespace. Parameter routes also
// own the corresponding concrete paths.
func ValidateLegacyPath(path string) error {
	if path == "/v1/subscribe/config" {
		return nil
	}
	if !strings.HasPrefix(path, "/v1/") && !strings.HasPrefix(path, "/v2/") && !strings.HasPrefix(path, "/api/edge/") {
		return nil
	}
	engine := server.New()
	RegisterHandlers(engine, Dependencies{})
	notify.RegisterNotifyHandlers(engine, nil)
	parts := strings.Split(path, "/")
	for _, route := range engine.Routes() {
		if route.Method != http.MethodGet {
			continue
		}
		pattern := strings.Split(route.Path, "/")
		if len(pattern) != len(parts) {
			continue
		}
		matches := true
		for i, segment := range pattern {
			if !strings.HasPrefix(segment, ":") && segment != parts[i] {
				matches = false
				break
			}
		}
		if matches {
			return fmt.Errorf("legacy subscription path %q conflicts with GET %s", path, route.Path)
		}
	}
	return nil
}
