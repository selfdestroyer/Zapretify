package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"runtime"

	"zapretify/core/logger"
	"zapretify/core/updater"
	"zapretify/core/zapret"
)

//go:embed bin/zapret2/2.0.0/strategies.json
var trustedEngineCatalog []byte

//go:embed bin/zapret2/2.0.0/LICENSE.txt
var trustedEngineLicense []byte

type EngineBundleStatus struct {
	Version string `json:"version"`
	State   string `json:"state"`
	Message string `json:"message"`
}

func (a *App) recoverEngineBundle() {
	if runtime.GOOS != "windows" {
		return
	}
	recovered, err := updater.RecoverEngineBundle(a.binDir)
	if err != nil {
		logger.Log("[Updater] Не удалось восстановить прерванное обновление Zapret 2: %v", err)
	} else if recovered {
		a.reloadAssets()
	}
}

func (a *App) syncEngineBundle(auto bool) *EngineBundleStatus {
	if runtime.GOOS != "windows" {
		return nil
	}
	status := &EngineBundleStatus{Version: updater.EngineBundleVersion}
	if err := updater.ValidateEngineBundle(updater.EngineBundleDir(a.binDir)); err == nil {
		status.State, status.Message = "verified", "Все файлы комплекта прошли проверку."
		return status
	} else {
		logger.Log("[Updater] Комплект Zapret 2 не прошёл проверку: %v", err)
	}
	if auto {
		status.State, status.Message = "repair_needed", "Нажмите «Обновить базы», чтобы восстановить комплект."
		return status
	}

	candidate, err := updater.PrepareEngineBundle(context.Background(), a.binDir, trustedEngineCatalog, trustedEngineLicense)
	if err == nil {
		defer os.RemoveAll(candidate)
		err = a.replaceEngineBundle(candidate)
	}
	if err != nil {
		logger.Log("[Updater] Восстановление комплекта Zapret 2: %v", err)
		status.State, status.Message = "error", err.Error()
		return status
	}

	status.State, status.Message = "repaired", "Комплект восстановлен из проверенного архива Flowseal."
	return status
}

func (a *App) replaceEngineBundle(candidate string) error {
	a.protectionMu.Lock()
	defer a.protectionMu.Unlock()
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()

	if a.shuttingDown {
		return context.Canceled
	}
	if a.autoBenchmarkActive || a.isBenchmarkRunning() {
		return fmt.Errorf("дождитесь окончания подбора стратегий и снова нажмите «Обновить базы»")
	}

	previous := a.snapshotZapretState()
	strategy := zapret.Strategy{ID: previous.strategy}
	wasRunning := previous.procRunning && strategy.UsesZapret2()
	if wasRunning {
		if err := a.stopZapret(); err != nil {
			return fmt.Errorf("не удалось остановить Zapret 2: %w", err)
		}
	}

	err := updater.ReplaceEngineBundle(a.binDir, candidate, func() error {
		if a.registry != nil {
			if err := a.registry.Load(); err != nil {
				return fmt.Errorf("не удалось перечитать стратегии: %w", err)
			}
		}
		if !wasRunning {
			return nil
		}
		// Release the executable and DLL before the directory transaction commits or reverts.
		startErr := a.startZapret(previous.strategy)
		stopErr := a.stopZapret()
		return errors.Join(startErr, stopErr)
	})
	if err != nil {
		a.reloadAssets()
		if wasRunning {
			// The set that triggered repair may be damaged. Restore it on disk for recovery
			// but do not launch it unless it passes verification.
			if updater.ValidateEngineBundle(updater.EngineBundleDir(a.binDir)) == nil {
				err = errors.Join(err, a.startZapret(previous.strategy))
			} else {
				err = errors.Join(err, errors.New("Zapret 2 остановлен. Повторите восстановление комплекта."))
			}
		}
		return err
	}
	if wasRunning {
		if err := a.startZapret(previous.strategy); err != nil {
			return fmt.Errorf("комплект восстановлен, но стратегия не запустилась: %w", err)
		}
	}
	return nil
}
