package verify

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

// PaymentToken restates the rule the callback URLs depend on; changing it
// breaks URLs already given to a gateway.
func PaymentToken(id int64, uuid string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "v2b2ppanel/payment/%d/%s", id, uuid))
	t := base64.RawURLEncoding.EncodeToString(h[:])
	return strings.ReplaceAll(strings.ReplaceAll(t, "-", "a"), "_", "b")[:16]
}
