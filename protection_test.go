package main

import (
	"errors"
	"strings"
	"testing"

	"zapretify/core/config"
)

func TestSwitchProtectionRequiresSelectedComponents(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.App.LaunchZapret = false
	cfg.App.LaunchTelegram = false
	app := &App{cfg: cfg}
	if err := app.SwitchProtection("start"); err == nil || !strings.Contains(err.Error(), "выберите компоненты") {
		t.Fatalf("want component-selection error, got %v", err)
	}
}

func TestSwitchProtectionChecksStrategyOnlyWhenZapretIsSelected(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Zapret.Strategy = ""
	app := &App{cfg: cfg}
	if err := app.SwitchProtection("start"); !errors.Is(err, errZapretStrategyRequired) {
		t.Fatalf("want first-run strategy check, got %v", err)
	}
	cfg.App.LaunchZapret = false
	if err := app.SwitchProtection("start"); err == nil || errors.Is(err, errZapretStrategyRequired) {
		t.Fatalf("expected to attempt Telegram without requiring a Zapret strategy, got %v", err)
	}
}
