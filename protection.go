package main

import (
	"errors"
	"fmt"

	"zapretify/core/config"
)

// SwitchProtection applies the same saved choices from the window and the tray.
func (a *App) SwitchProtection(action string) error {
	a.protectionMu.Lock()
	defer a.protectionMu.Unlock()
	defer TriggerTrayUpdate()

	cfg := a.cfg.Clone()
	if a.isBenchmarkRunning() {
		return fmt.Errorf("дождитесь завершения подбора стратегий")
	}
	if action != "stop" {
		if !cfg.App.LaunchZapret && !cfg.App.LaunchTelegram {
			return fmt.Errorf("выберите компоненты в настройках запуска")
		}
		if cfg.App.LaunchZapret && cfg.Zapret.Strategy == "" {
			return errZapretStrategyRequired
		}
	}
	if action == "stop" || action == "restart" {
		var stopErrors []error
		if a.zapretRequested() {
			if err := a.StopZapret(); err != nil {
				stopErrors = append(stopErrors, fmt.Errorf("Zapret: %w", err))
			}
		}
		if a.GetTGProxyStatus() {
			if err := a.StopTGProxy(); err != nil {
				stopErrors = append(stopErrors, fmt.Errorf("Telegram: %w", err))
			}
		}
		if err := errors.Join(stopErrors...); err != nil || action == "stop" {
			return err
		}
	}

	return a.startProtectionComponents(cfg, cfg.App.LaunchZapret, cfg.App.LaunchTelegram)
}

func startupComponents(cfg *config.Config, goos string) (zapret, telegram bool) {
	if (goos == "windows" || goos == "darwin") && cfg.App.StartMinimized {
		return cfg.App.LaunchZapret, cfg.App.LaunchTelegram
	}
	return cfg.Zapret.AutostartService && cfg.Zapret.ServiceMode, cfg.TGProxy.Autostart
}

func (a *App) startProtectionComponents(cfg *config.Config, zapret, telegram bool) error {
	var startErrors []error
	if zapret && !a.zapretRequested() {
		if err := a.StartZapret(cfg.Zapret.Strategy); err != nil {
			startErrors = append(startErrors, fmt.Errorf("Zapret: %w", err))
		}
	}
	if telegram && !a.GetTGProxyStatus() {
		if err := a.StartTGProxy(); err != nil {
			startErrors = append(startErrors, fmt.Errorf("Telegram: %w", err))
		}
	}
	return errors.Join(startErrors...)
}
