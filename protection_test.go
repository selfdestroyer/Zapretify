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

func TestWindowsMinimizedStartupUsesMasterSelections(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.App.StartMinimized = true
	cfg.TGProxy.Autostart = true
	cfg.Zapret.AutostartService = true
	cfg.Zapret.ServiceMode = true
	for _, choices := range []struct{ zapret, telegram bool }{
		{true, true},
		{true, false},
		{false, true},
		{false, false},
	} {
		cfg.App.LaunchZapret = choices.zapret
		cfg.App.LaunchTelegram = choices.telegram
		z, tg := startupComponents(cfg, "windows")
		if z != choices.zapret || tg != choices.telegram {
			t.Errorf("selected %+v, got Zapret=%v Telegram=%v", choices, z, tg)
		}
	}
	for _, goos := range []string{"windows", "darwin"} {
		cfg.App.StartMinimized = goos == "darwin"
		z, tg := startupComponents(cfg, goos)
		if !z || !tg {
			t.Errorf("%s standard startup did not preserve component autostart", goos)
		}
	}
}

func TestMinimizedStartupAttemptsTelegramWhenZapretHasNoStrategy(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Zapret.Strategy = ""
	app := &App{cfg: cfg}
	err := app.startProtectionComponents(cfg, true, true)
	if !errors.Is(err, errZapretStrategyRequired) || !strings.Contains(err.Error(), "Telegram:") {
		t.Fatalf("want independent startup of both components, got %v", err)
	}
}
