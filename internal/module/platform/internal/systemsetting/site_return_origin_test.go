package systemsetting

import (
	"context"
	"testing"

	"github.com/perfect-panel/backend/internal/config"
	dto "github.com/perfect-panel/backend/internal/module/platform/contract"
)

func TestPaymentReturnAnyOriginSurvivesClientsThatOmitIt(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	on, off := true, false

	runtimeValue := func() bool {
		t.Helper()
		rows, err := w.system.GetSiteConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var site config.SiteConfig
		if err := config.DecodeSystemConfig(rows, &site); err != nil {
			t.Fatalf("stored site settings do not decode: %v", err)
		}
		return site.PaymentReturnAnyOrigin
	}
	stored := func() *bool {
		t.Helper()
		got, err := w.svc.GetSiteConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got.PaymentReturnAnyOrigin
	}

	if err := w.svc.UpdateSiteConfig(ctx, &dto.SiteConfig{SiteName: "Panel"}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != nil {
		t.Fatalf("never set, read back %v", *got)
	}
	if runtimeValue() {
		t.Fatal("never set, but enabled at runtime")
	}

	if err := w.svc.UpdateSiteConfig(ctx, &dto.SiteConfig{SiteName: "Panel", PaymentReturnAnyOrigin: &on}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got == nil || !*got {
		t.Fatalf("enabled, read back %v", got)
	}
	if !runtimeValue() {
		t.Fatal("enabled, but not at runtime")
	}

	if err := w.svc.UpdateSiteConfig(ctx, &dto.SiteConfig{SiteName: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got == nil || !*got {
		t.Fatalf("an update without the field changed it to %v", got)
	}
	if !runtimeValue() {
		t.Fatal("an update without the field disabled it at runtime")
	}
	if got, _ := w.svc.GetSiteConfig(ctx); got.SiteName != "Renamed" {
		t.Fatalf("site name = %q", got.SiteName)
	}

	if err := w.svc.UpdateSiteConfig(ctx, &dto.SiteConfig{SiteName: "Renamed", PaymentReturnAnyOrigin: &off}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got == nil || *got {
		t.Fatalf("disabled, read back %v", got)
	}
	if runtimeValue() {
		t.Fatal("disabled, but still enabled at runtime")
	}
}
