//go:build windows

package zapret

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"zapretify/core/config"
	"zapretify/core/logger"
	"zapretify/core/platform"
)

const (
	ServiceName = "zapret"
	DisplayName = "zapret"
)

func GetServiceStatus() (string, string, error) {
	stratName := ""
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `System\CurrentControlSet\Services\`+ServiceName, registry.QUERY_VALUE)
	if err == nil {
		val, _, _ := k.GetStringValue("zapret-strategy")
		stratName = val
		k.Close()
	}

	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return getServiceStatusFallback(stratName)
	}
	defer windows.CloseServiceHandle(hSCM)

	serviceNamePtr, _ := windows.UTF16PtrFromString(ServiceName)
	hService, err := windows.OpenService(hSCM, serviceNamePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "NOT_INSTALLED", "", nil
	}
	defer windows.CloseServiceHandle(hService)

	var status windows.SERVICE_STATUS
	err = windows.QueryServiceStatus(hService, &status)
	if err != nil {
		return "STOPPED", stratName, err
	}

	switch status.CurrentState {
	case windows.SERVICE_RUNNING:
		return "RUNNING", stratName, nil
	case windows.SERVICE_START_PENDING:
		return "START_PENDING", stratName, nil
	case windows.SERVICE_STOP_PENDING:
		return "STOP_PENDING", stratName, nil
	default:
		return "STOPPED", stratName, nil
	}
}

func getServiceStatusFallback(stratName string) (string, string, error) {
	fallbackCmd := exec.Command("sc", "query", ServiceName)
	platform.HideWindow(fallbackCmd)
	out, _ := fallbackCmd.CombinedOutput()
	outStr := string(out)

	if strings.Contains(outStr, "1060") || strings.Contains(strings.ToLower(outStr), "not exist") {
		return "NOT_INSTALLED", "", nil
	}

	stateStr := "STOPPED"
	if strings.Contains(outStr, "RUNNING") {
		stateStr = "RUNNING"
	} else if strings.Contains(outStr, "START_PENDING") {
		stateStr = "START_PENDING"
	} else if strings.Contains(outStr, "STOP_PENDING") {
		stateStr = "STOP_PENDING"
	}

	return stateStr, stratName, nil
}

func InstallService(
	strategyID string,
	binDir string,
	listsDir string,
	gameFilterMode string,
	gameTCPRange string,
	gameUDPRange string,
) error {
	strat, ok := GetRegistry().Find(strategyID)
	if !ok {
		return fmt.Errorf("стратегия не найдена: %s", strategyID)
	}

	// 1. Ensure all user list files exist
	if err := EnsureUserLists(listsDir); err != nil {
		return fmt.Errorf("ошибка создания файлов списков: %v", err)
	}

	if err := StopService(binDir); err != nil {
		return err
	}

	// 3. Enable TCP timestamps
	_ = platform.RunHidden("netsh", "interface", "tcp", "set", "global", "timestamps=enabled")

	// 4. Construct ImagePath command line
	binaryPath := serviceCommand(*strat, binDir, listsDir, gameFilterMode, gameTCPRange, gameUDPRange, config.Get().Clone().Zapret.YouTubeWSMode)

	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("ошибка доступа к диспетчеру служб Windows (требуются права администратора): %v", err)
	}
	defer windows.CloseServiceHandle(hSCM)

	serviceNamePtr, _ := windows.UTF16PtrFromString(ServiceName)
	displayNamePtr, _ := windows.UTF16PtrFromString(DisplayName)
	binaryPathPtr, err := windows.UTF16PtrFromString(binaryPath)
	if err != nil {
		return fmt.Errorf("некорректная команда запуска службы: %w", err)
	}

	// Check if service already exists to avoid DELETE_PENDING errors
	hService, openErr := windows.OpenService(hSCM, serviceNamePtr, windows.SERVICE_ALL_ACCESS)
	if openErr == nil {
		// Update service configuration in place
		err = windows.ChangeServiceConfig(
			hService,
			windows.SERVICE_NO_CHANGE,
			windows.SERVICE_AUTO_START,
			windows.SERVICE_ERROR_NORMAL,
			binaryPathPtr,
			nil, nil, nil, nil, nil,
			displayNamePtr,
		)
		if err != nil {
			windows.CloseServiceHandle(hService)
			return fmt.Errorf("ошибка обновления конфигурации службы: %v", err)
		}
	} else {
		// Create new service
		hService, err = windows.CreateService(
			hSCM,
			serviceNamePtr,
			displayNamePtr,
			windows.SERVICE_ALL_ACCESS,
			windows.SERVICE_WIN32_OWN_PROCESS,
			windows.SERVICE_AUTO_START,
			windows.SERVICE_ERROR_NORMAL,
			binaryPathPtr,
			nil, nil, nil, nil, nil,
		)
		if err != nil {
			return fmt.Errorf("ошибка создания службы: %v", err)
		}
	}
	defer windows.CloseServiceHandle(hService)

	// Set Description and metadata in registry
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `System\CurrentControlSet\Services\`+ServiceName, registry.SET_VALUE); err == nil {
		_ = k.SetStringValue("Description", "Zapret DPI bypass software")
		_ = k.SetStringValue("zapret-strategy", strat.Name)
		_ = k.SetStringValue("zapret-discord-youtube", strat.ID)
		k.Close()
	}

	logger.Log("[Zapret] Запуск службы со стратегией %s", strat.Name)
	err = windows.StartService(hService, 0, nil)
	if err != nil && err != windows.ERROR_SERVICE_ALREADY_RUNNING {
		return fmt.Errorf("служба создана, но запуск не удался: %v", err)
	}

	// 6. Wait for service to become RUNNING
	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		var status windows.SERVICE_STATUS
		if err := windows.QueryServiceStatus(hService, &status); err == nil {
			if status.CurrentState == windows.SERVICE_RUNNING {
				return nil
			}
			if status.CurrentState == windows.SERVICE_STOPPED {
				return fmt.Errorf("служба зарегистрирована, но процесс движка аварийно остановился (ExitCode: %d, Win32: %d). Проверьте файлы в bin/ и lists/",
					status.ServiceSpecificExitCode, status.Win32ExitCode)
			}
		}
	}

	return fmt.Errorf("служба Zapret не перешла в состояние RUNNING")
}

func RemoveService(binDir string) error {
	if err := StopService(binDir); err != nil {
		return err
	}

	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_ALL_ACCESS)
	if err == nil {
		serviceNamePtr, _ := windows.UTF16PtrFromString(ServiceName)
		hService, err := windows.OpenService(hSCM, serviceNamePtr, windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS|windows.DELETE)
		if err == nil {
			var status windows.SERVICE_STATUS
			_ = windows.ControlService(hService, windows.SERVICE_CONTROL_STOP, &status)
			_ = windows.DeleteService(hService)
			windows.CloseServiceHandle(hService)
		}
		windows.CloseServiceHandle(hSCM)
	}

	_ = platform.RunHidden("net", "stop", "WinDivert")
	_ = platform.RunHidden("sc", "delete", "WinDivert")
	_ = platform.RunHidden("net", "stop", "WinDivert14")
	_ = platform.RunHidden("sc", "delete", "WinDivert14")
	time.Sleep(300 * time.Millisecond)
	return nil
}

func StartService(binDir string) error {
	platform.KillImageInDir("winws.exe", binDir)

	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("ошибка диспетчера служб: %v", err)
	}
	defer windows.CloseServiceHandle(hSCM)

	serviceNamePtr, _ := windows.UTF16PtrFromString(ServiceName)
	hService, err := windows.OpenService(hSCM, serviceNamePtr, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return fmt.Errorf("служба zapret не установлена в системе")
	}
	defer windows.CloseServiceHandle(hService)

	_ = platform.RunHidden("netsh", "interface", "tcp", "set", "global", "timestamps=enabled")

	err = windows.StartService(hService, 0, nil)
	if err != nil && err != windows.ERROR_SERVICE_ALREADY_RUNNING {
		return fmt.Errorf("ошибка вызова StartService: %v", err)
	}

	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		var status windows.SERVICE_STATUS
		if err := windows.QueryServiceStatus(hService, &status); err == nil {
			if status.CurrentState == windows.SERVICE_RUNNING {
				return nil
			}
			if status.CurrentState == windows.SERVICE_STOPPED {
				return fmt.Errorf("служба запустилась, но аварийно остановилась (ExitCode: %d, Win32: %d)",
					status.ServiceSpecificExitCode, status.Win32ExitCode)
			}
		}
	}
	return nil
}

func serviceCommand(strategy Strategy, binDir, listsDir, gameMode, tcp, udp, youtubeWS string) string {
	if !strategy.UsesZapret2() {
		raw := buildProcessedRawArgs(strategy.RawArgs, binDir, listsDir, gameMode, tcp, udp)
		return fmt.Sprintf(`"%s" %s`, filepath.Join(binDir, "winws.exe"), raw)
	}
	exe, _, args := strategy.processCommand(binDir, listsDir, gameMode, tcp, udp, youtubeWS)
	return windows.ComposeCommandLine(append([]string{exe}, args...))
}

func ServiceSettingsMatch(id, binDir, listsDir string, cfg config.ZapretConfig) bool {
	strategy, ok := GetRegistry().Find(id)
	if !ok {
		return false
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `System\CurrentControlSet\Services\`+ServiceName, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	current, _, err := key.GetStringValue("ImagePath")
	return err == nil && current == serviceCommand(*strategy, binDir, listsDir, cfg.GameFilterMode, cfg.GameFilterTCP, cfg.GameFilterUDP, cfg.YouTubeWSMode)
}

func StopService(binDir string) error {
	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("диспетчер служб: %w", err)
	}
	defer windows.CloseServiceHandle(hSCM)

	name, _ := windows.UTF16PtrFromString(ServiceName)
	service, err := windows.OpenService(hSCM, name, windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS)
	if err != nil && err != windows.ERROR_SERVICE_DOES_NOT_EXIST {
		return fmt.Errorf("не удалось открыть службу Zapret: %w", err)
	}
	if service != 0 {
		defer windows.CloseServiceHandle(service)
		var status windows.SERVICE_STATUS
		if err := windows.QueryServiceStatus(service, &status); err != nil {
			return err
		}
		if status.CurrentState != windows.SERVICE_STOPPED && status.CurrentState != windows.SERVICE_STOP_PENDING {
			_ = windows.ControlService(service, windows.SERVICE_CONTROL_STOP, &status)
		}
	}

	platform.KillImageInDir("winws.exe", binDir)
	platform.KillImageInDir("winws2.exe", filepath.Join(zapret2Dir(binDir), "bin"))

	if service != 0 {
		for i := 0; i < 20; i++ {
			var status windows.SERVICE_STATUS
			if err := windows.QueryServiceStatus(service, &status); err != nil {
				return err
			}
			if status.CurrentState == windows.SERVICE_STOPPED {
				return nil
			}
			time.Sleep(150 * time.Millisecond)
		}
		return fmt.Errorf("служба Zapret не остановилась")
	}
	return nil
}
