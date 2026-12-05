package main

import (
	"errors"
	"fmt"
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
		if a.IsZapretRunning() {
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

	var startErrors []error
	if cfg.App.LaunchZapret && !a.IsZapretRunning() {
		if err := a.StartZapret(cfg.Zapret.Strategy); err != nil {
			startErrors = append(startErrors, fmt.Errorf("Zapret: %w", err))
		}
	}
	if cfg.App.LaunchTelegram && !a.GetTGProxyStatus() {
		if err := a.StartTGProxy(); err != nil {
			startErrors = append(startErrors, fmt.Errorf("Telegram: %w", err))
		}
	}
	return errors.Join(startErrors...)
}
