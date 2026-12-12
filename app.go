package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"zapretify/core/config"
	"zapretify/core/logger"
	"zapretify/core/macdaemon"
	"zapretify/core/platform"
	"zapretify/core/tgproxy"
	"zapretify/core/updater"
	"zapretify/core/zapret"
)

func runHidden(name string, args ...string) error {
	return platform.RunHidden(name, args...)
}

type SingleBenchmarkStatus struct {
	Running    bool                    `json:"running"`
	Done       bool                    `json:"done"`
	StrategyID string                  `json:"strategy_id"`
	Result     *zapret.BenchmarkResult `json:"result,omitempty"`
	Error      string                  `json:"error,omitempty"`
}

type App struct {
	ctx                 context.Context
	appDir              string
	binDir              string
	listsDir            string
	shutdownOnce        sync.Once
	protectionMu        sync.Mutex
	engineFilesMu       sync.Mutex
	autoBenchmarkActive bool
	shuttingDown        bool

	cfg      *config.Config
	runner   zapret.Engine
	registry *zapret.StrategyRegistry
	tgServer *tgproxy.Server

	benchMu     sync.RWMutex
	benchStatus SingleBenchmarkStatus

	syncMu     sync.RWMutex
	syncStatus AssetSyncStatus
}

// AssetSyncStatus describes the background synchronisation of host lists and strategies.
type AssetSyncStatus struct {
	Running bool                        `json:"running"`
	Done    bool                        `json:"done"`
	Auto    bool                        `json:"auto"` // started by the application on launch, not by the user
	Summary *updater.AssetUpdateSummary `json:"summary,omitempty"`
	Error   string                      `json:"error,omitempty"`
	Engine  *EngineBundleStatus         `json:"engine,omitempty"`
}

// startupAssetSyncDelay lets autostarted services settle before the bases are downloaded.
const startupAssetSyncDelay = 3 * time.Second

// zapretState remembers what was running before a benchmark so it can be restored afterwards.
type zapretState struct {
	serviceRunning bool
	procRunning    bool
	strategy       string
}

func NewApp() *App {
	return NewAppWith(
		config.Get(),
		defaultEngine(),
		zapret.GetRegistry(),
		tgproxy.GetServer(),
	)
}

func NewAppWith(cfg *config.Config, runner zapret.Engine, registry *zapret.StrategyRegistry, tgServer *tgproxy.Server) *App {
	appDir := config.AppDir()
	binDir := filepath.Join(appDir, "bin")
	listsDir := filepath.Join(appDir, "lists")

	_ = zapret.EnsureUserLists(listsDir)

	return &App{
		appDir:   appDir,
		binDir:   binDir,
		listsDir: listsDir,
		cfg:      cfg,
		runner:   runner,
		registry: registry,
		tgServer: tgServer,
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	// Clean up any orphan winws process left over from a previous unexpected crash
	zapret.CleanupOrphans(a.binDir)
	a.recoverEngineBundle()

	cfg := a.cfg.Clone()
	startZapret, startTelegram := startupComponents(cfg, runtime.GOOS)
	if err := a.startProtectionComponents(cfg, startZapret, startTelegram); err != nil {
		logger.Log("[App] Автозапуск компонентов: %v", err)
	}

	// The real autostart registration (scheduled task / Run key) may have been created by the
	// installer or removed manually: make the stored setting reflect reality.
	go a.reconcileAutostart()

	go func() {
		time.Sleep(500 * time.Millisecond)
		TriggerTrayUpdate()
	}()

	if cfg.App.AutoUpdateAssets {
		go func() {
			time.Sleep(startupAssetSyncDelay)
			if err := a.startAssetSync(true); err != nil {
				logger.Log("[Updater] Автообновление баз при запуске не запущено: %v", err)
			}
		}()
	}
}

func (a *App) reconcileAutostart() {
	// One-way sync only: if autostart is registered in the system but the setting says "off"
	// (installer option), switch the setting on. A failed query as a non-elevated user must never
	// switch a user's choice off.
	if a.cfg.Clone().App.AutostartApp || !config.IsAppAutostart() {
		return
	}
	logger.Log("[App] В системе найден автозапуск Zapretify (создан установщиком); настройка синхронизирована.")
	if err := a.cfg.Update(func(c *config.Config) { c.App.AutostartApp = true }); err != nil {
		logger.Log("[App] Не удалось сохранить состояние автозапуска: %v", err)
	}
}

// Config
func (a *App) GetConfig() *config.Config {
	return a.cfg.Clone()
}

func (a *App) SaveConfig(cfg *config.Config) error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	// Register/unregister autostart only when the user actually changed it. Doing it on every save
	// would silently undo an autostart created outside of the application (e.g. by the installer).
	if cfg.App.AutostartApp != a.cfg.Clone().App.AutostartApp {
		if err := config.SetAppAutostart(cfg.App.AutostartApp); err != nil {
			return fmt.Errorf("автозапуск: %w", err)
		}
	}
	return a.cfg.Update(func(c *config.Config) {
		c.App = cfg.App
		profiles, active := c.Zapret.Profiles, c.Zapret.ActiveProfile
		if c.Zapret.Strategy != cfg.Zapret.Strategy {
			active = ""
		}
		c.Zapret = cfg.Zapret
		c.Zapret.Profiles, c.Zapret.ActiveProfile = profiles, active
		c.TGProxy = cfg.TGProxy
	})
}

// Zapret
func (a *App) GetStrategies(engineMode string) []zapret.Strategy {
	if a.registry == nil {
		return nil
	}
	catalog := a.registry.List()
	strategies := make([]zapret.Strategy, 0, len(catalog))
	for _, strategy := range catalog {
		if strategy.SupportsEngine(engineMode) && platformSupportsStrategy(strategy) {
			strategies = append(strategies, strategy)
		}
	}
	return strategies
}

func (a *App) IsValidStrategy(id string) bool {
	return a.isStrategyForEngine(id, a.cfg.Clone().Zapret.EngineMode)
}

func (a *App) isStrategyForEngine(id, engineMode string) bool {
	if id == "" {
		return true
	}
	if a.registry == nil {
		return true
	}
	strategy, ok := a.registry.Find(id)
	return ok && strategy.SupportsEngine(engineMode) && platformSupportsStrategy(*strategy)
}

func platformSupportsStrategy(strategy zapret.Strategy) bool {
	return runtime.GOOS != "darwin" || macdaemon.SupportsStrategy(strategy)
}

// Protection requested can be true while the macOS daemon is waiting for the network.
func (a *App) zapretRequested() bool {
	if status, ok := a.runner.(interface{ ProtectionRequested() bool }); ok {
		return status.ProtectionRequested()
	}
	return a.IsZapretRunning()
}

func (a *App) GetZapretStatus() map[string]interface{} {
	cfg := a.cfg.Clone()
	svcState, stratName, _ := zapret.GetServiceStatus()
	procRunning := false
	if a.runner != nil {
		procRunning = a.runner.IsRunning()
	}

	isRunning := svcState == "RUNNING" || procRunning
	activeStrategy := ""
	if procRunning {
		activeStrategy = a.runner.GetActiveStrategy()
	} else if svcState == "RUNNING" && a.registry != nil {
		for _, strategy := range a.registry.List() {
			if strategy.Name == stratName {
				activeStrategy = strategy.ID
				break
			}
		}
	}

	return map[string]interface{}{
		"active_strategy":   activeStrategy,
		"is_running":        isRunning,
		"service_state":     svcState,
		"service_strategy":  stratName,
		"proc_running":      procRunning,
		"current_strategy":  cfg.Zapret.Strategy,
		"service_mode":      cfg.Zapret.ServiceMode,
		"autostart_service": cfg.Zapret.AutostartService,
		"autostart_app":     cfg.App.AutostartApp,
	}
}

func (a *App) IsZapretRunning() bool {
	svcState, _, _ := zapret.GetServiceStatus()
	procRunning := false
	if a.runner != nil {
		procRunning = a.runner.IsRunning()
	}
	return svcState == "RUNNING" || procRunning
}

var errZapretStrategyRequired = errors.New("сначала подберите или выберите стратегию Zapret")

var errZapretInvalidSelection = errors.New("стратегия недоступна для выбранного ядра")

// ApplyZapretStrategy saves the selection and replaces Zapret only if protection is active.
func (a *App) ApplyZapretStrategy(strategyID string) error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	before := a.cfg.Clone().Zapret
	next := before
	next.Strategy = strategyID
	if before.Strategy != strategyID {
		next.ActiveProfile = ""
	}
	return a.applyZapretSelection(before, next)
}

// applyZapretSelection runs under engineFilesMu so a failed restart can restore the full selection.
func (a *App) applyZapretSelection(before, next config.ZapretConfig) error {
	if a.autoBenchmarkActive || a.isBenchmarkRunning() {
		return fmt.Errorf("идёт тестирование стратегий — дождитесь его завершения")
	}

	strategyID := next.Strategy
	if strategyID == "" || a.registry == nil || !a.isStrategyForEngine(strategyID, before.EngineMode) {
		return errZapretInvalidSelection
	}

	prev := a.snapshotZapretState()
	save := func(selection config.ZapretConfig) error {
		return a.cfg.Update(func(c *config.Config) {
			c.Zapret.Strategy = selection.Strategy
			c.Zapret.ActiveProfile = selection.ActiveProfile
			c.Zapret.Profiles = selection.Profiles
		})
	}
	changed := before.Strategy != strategyID || before.ActiveProfile != next.ActiveProfile || !slices.Equal(before.Profiles, next.Profiles)
	if changed {
		if err := save(next); err != nil {
			return err
		}
	}
	if (!prev.procRunning && !prev.serviceRunning) || prev.strategy == strategyID {
		return nil
	}

	if err := a.startZapret(strategyID); err != nil {
		applyErr := fmt.Errorf("не удалось запустить выбранную стратегию: %w", err)
		if changed {
			if err := save(before); err != nil {
				applyErr = errors.Join(applyErr, fmt.Errorf("не удалось вернуть прежний выбор: %w", err))
			}
		}

		activeID := prev.strategy
		if activeID == "" {
			activeID = before.Strategy
		}
		if activeID != "" {
			if err := a.startZapret(activeID); err != nil {
				applyErr = errors.Join(applyErr, fmt.Errorf("не удалось восстановить Zapret: %w", err))
			}
		}
		return applyErr
	}
	return nil
}

func (a *App) StartZapret(strategyID string) error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	if a.autoBenchmarkActive || a.isBenchmarkRunning() {
		return fmt.Errorf("идёт тестирование стратегий — дождитесь его завершения")
	}
	return a.startZapret(strategyID)
}

func (a *App) startZapret(strategyID string) error {
	cfg := a.cfg.Clone()
	if strategyID == "" {
		strategyID = cfg.Zapret.Strategy
	}
	if strategyID == "" {
		return errZapretStrategyRequired
	}

	if !a.isStrategyForEngine(strategyID, cfg.Zapret.EngineMode) {
		return fmt.Errorf("стратегия недоступна для выбранного ядра: %s", strategyID)
	}

	logger.Log("[Zapret] Запуск стратегии '%s' (service_mode=%v)...", strategyID, cfg.Zapret.ServiceMode)

	_ = zapret.EnsureUserLists(a.listsDir)
	_ = zapret.SetIPSetMode(a.listsDir, cfg.Zapret.IPSetMode)

	// Stop the previous process before it can overlap the new engine.
	if a.runner != nil {
		if err := a.runner.Stop(); err != nil {
			return err
		}
	}

	if cfg.Zapret.ServiceMode {
		status, _, _ := zapret.GetServiceStatus()
		matches := zapret.ServiceSettingsMatch(strategyID, a.binDir, a.listsDir, cfg.Zapret)
		if matches {
			if status == "RUNNING" {
				return nil
			}
			if status == "STOPPED" {
				return zapret.StartService(a.binDir)
			}
		}
		return zapret.InstallService(strategyID, a.binDir, a.listsDir, cfg.Zapret.GameFilterMode, cfg.Zapret.GameFilterTCP, cfg.Zapret.GameFilterUDP)
	}

	// Portable process runner
	if a.runner == nil {
		return fmt.Errorf("process runner is not initialized")
	}
	// Тот же фильтр WinDivert может держать служба zapret (запущена, хотя режим службы выключен, или
	// не смогла стартовать выше) либо winws.exe из нашей папки bin, оставшийся от прошлого сеанса.
	// Тогда новый winws сразу завершается с «already running with the same filter». StopService
	// останавливает службу и завершает только winws.exe из a.binDir; чужие копии не трогаются.
	if err := zapret.StopService(a.binDir); err != nil {
		return fmt.Errorf("не удалось остановить службу перед запуском: %w", err)
	}
	err := a.runner.Start(strategyID, a.binDir, a.listsDir, cfg.Zapret.GameFilterMode, cfg.Zapret.GameFilterTCP, cfg.Zapret.GameFilterUDP)
	if err != nil {
		logger.Log("[Zapret] %s: %v", pfText("Ошибка запуска процесса runner", "Ошибка запуска Zapret"), err)
		return err
	}
	logger.Log("[Zapret] %s", pfText("Фоновый процесс runner успешно запущен.", "Zapret запущен."))
	return nil
}

func (a *App) StopZapret() error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	return a.stopZapret()
}

func (a *App) stopZapret() error {
	logger.Log("[Zapret] Запрос остановки...")
	var runnerErr error
	if a.runner != nil {
		runnerErr = a.runner.Stop()
	}
	if err := errors.Join(runnerErr, zapret.StopService(a.binDir)); err != nil {
		return err
	}
	logger.Log("[Zapret] Остановка завершена.")
	return nil
}

// isNoSuchProcess reports whether a failed "taskkill" only means that there was nothing to kill.
func isNoSuchProcess(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 128
}

// ForceKillZapret is the explicit "emergency reset" button: unlike the regular Stop it terminates
// EVERY winws.exe in the system (the user asked for a full reset), so the UI asks for confirmation.
func (a *App) ForceKillZapret() error {
	logger.Log("[Zapret] %s", pfText("Аварийный сброс: завершение всех процессов winws.exe...", "Аварийная остановка движка обхода..."))
	var errs []error
	if a.runner != nil {
		if err := a.runner.Stop(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := zapret.StopService(a.binDir); err != nil {
		errs = append(errs, err)
	}
	if runtime.GOOS == "windows" {
		if err := runHidden("taskkill", "/IM", "winws.exe", "/F", "/T"); err != nil && !isNoSuchProcess(err) {
			errs = append(errs, fmt.Errorf("taskkill: %w", err))
		}
	}
	time.Sleep(200 * time.Millisecond)
	logger.Log("[Zapret] Аварийный сброс завершен.")
	return errors.Join(errs...)
}

// Shutdown гарантированно и полностью останавливает Zapret, WinDivert, Telegram Proxy и все зависимости
func (a *App) Shutdown() {
	a.shutdownOnce.Do(func() {
		a.engineFilesMu.Lock()
		defer a.engineFilesMu.Unlock()
		a.shuttingDown = true

		logger.Log("[App] ===================================================")
		logger.Log("[App] Завершение работы: остановка Zapret, tg-ws-proxy и всех зависимостей...")

		// 0. Остановка одиночного бенчмарка (если активен)
		a.benchMu.Lock()
		if a.benchStatus.Running {
			a.benchStatus.Running = false
			a.benchStatus.Done = true
			a.benchStatus.Error = "aborted by shutdown"
		}
		a.benchMu.Unlock()

		// 1. Остановка авто-тестирования/бенчмарка (если активно)
		zapret.StopAutoBenchmark()

		// 2. Остановка runner-процесса Zapret (winws.exe)
		logger.Log("[App] %s", pfText("Остановка фонового процесса Zapret (winws.exe)...", "Остановка Zapret..."))
		if a.runner != nil {
			_ = a.runner.Stop()
		}

		// 3. Остановка системной службы Windows zapret (если активна)
		if runtime.GOOS == "windows" {
			logger.Log("[App] Остановка системной службы Windows zapret...")
		}
		_ = zapret.StopService(a.binDir)

		// 4. Остановка Telegram Proxy
		logger.Log("[App] Остановка Telegram прокси...")
		_ = a.StopTGProxy()

		logger.Log("[App] Все службы, процессы Zapret и Telegram прокси успешно завершены.")
		logger.Log("[App] ===================================================")
	})
}

func (a *App) ForceExitAll() error {
	a.Shutdown()

	// Закрытие окон и гарантированное завершение процесса
	go func() {
		time.Sleep(100 * time.Millisecond)
		ExitGUIWindow()
		time.Sleep(100 * time.Millisecond)
		os.Exit(0)
	}()

	return nil
}

func (a *App) ResetDrivers() error {
	logger.Log("[Zapret] Полный сброс служб и драйвера WinDivert...")
	killErr := a.ForceKillZapret()
	_ = zapret.RemoveService(a.binDir)
	// "not loaded"/"not installed" are normal results here, so errors of these commands are ignored.
	_ = runHidden("net", "stop", "WinDivert")
	_ = runHidden("sc", "delete", "WinDivert")
	_ = runHidden("net", "stop", "WinDivert14")
	_ = runHidden("sc", "delete", "WinDivert14")
	time.Sleep(400 * time.Millisecond)
	logger.Log("[Zapret] Сброс WinDivert завершен.")
	return killErr
}

func (a *App) InstallZapretService(strategyID string) error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	cfg := a.cfg.Clone()
	if strategyID == "" {
		strategyID = cfg.Zapret.Strategy
	}
	if strategyID == "" {
		return errZapretStrategyRequired
	}
	if !a.isStrategyForEngine(strategyID, cfg.Zapret.EngineMode) {
		return fmt.Errorf("стратегия недоступна для выбранного ядра: %s", strategyID)
	}
	if a.runner != nil {
		if err := a.runner.Stop(); err != nil {
			return err
		}
	}
	_ = zapret.SetIPSetMode(a.listsDir, cfg.Zapret.IPSetMode)
	if !platform.IsAdmin() {
		return platform.RunAsAdmin("--install-service", strategyID)
	}
	return zapret.InstallService(strategyID, a.binDir, a.listsDir, cfg.Zapret.GameFilterMode, cfg.Zapret.GameFilterTCP, cfg.Zapret.GameFilterUDP)
}

func (a *App) RemoveZapretService() error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	if !platform.IsAdmin() {
		return platform.RunAsAdmin("--remove-service")
	}
	return zapret.RemoveService(a.binDir)
}

// Telegram Proxy
func (a *App) StartTGProxy() error {
	if a.tgServer == nil {
		return fmt.Errorf("tgproxy server is not initialized")
	}
	cfg := a.cfg.Clone()
	return a.tgServer.Start(
		cfg.TGProxy.Host,
		cfg.TGProxy.Port,
		cfg.TGProxy.Secret,
		cfg.TGProxy.CFProxy,
		cfg.TGProxy.H2,
		cfg.TGProxy.CFWorkerDomain,
		cfg.TGProxy.CFUserDomain,
		cfg.TGProxy.ForceTestDC,
		cfg.TGProxy.CFTransport,
	)
}

func (a *App) TGProxyDomains() []string {
	cfg := a.cfg.Clone().TGProxy
	domains := append([]string{}, cfg.CFWorkerDomain...)
	if cfg.CFProxy {
		domains = append(domains, tgproxy.CloudflareDomains(cfg.CFUserDomain)...)
	}
	return domains
}

func (a *App) StopTGProxy() error {
	if a.tgServer == nil {
		return nil
	}
	return a.tgServer.Stop()
}

func (a *App) GetTGProxyStatus() bool {
	if a.tgServer == nil {
		return false
	}
	return a.tgServer.IsRunning()
}

// TGProxyCFBlocked: the running Telegram proxy cannot reach its Cloudflare path (see tgproxy.CFProxyBlocked).
func (a *App) TGProxyCFBlocked() bool {
	return a.GetTGProxyStatus() && tgproxy.CFProxyBlocked()
}

func (a *App) GetTGProxyLink() string {
	if a.tgServer == nil {
		return ""
	}
	return a.tgServer.GetProxyLink()
}

func (a *App) PingTelegramDCs() map[string]float64 {
	dcs := map[string]string{
		"DC 1 (Miami)":     "149.154.175.50",
		"DC 2 (Amsterdam)": "149.154.167.220",
		"DC 3 (Miami)":     "149.154.175.100",
		"DC 4 (Amsterdam)": "149.154.167.91",
		"DC 5 (Singapore)": "91.108.56.165",
	}

	results := make(map[string]float64)
	for name, ip := range dcs {
		ok, lat := tgproxy.PingDC(ip, 443, 2*time.Second)
		if ok {
			results[name] = lat
		} else {
			results[name] = -1
		}
	}
	return results
}

// Tester & Diagnostics

// isBenchmarkRunning reports whether any strategy test (single or all strategies) is in progress.
func (a *App) isBenchmarkRunning() bool {
	a.benchMu.RLock()
	single := a.benchStatus.Running
	a.benchMu.RUnlock()
	return single || zapret.GetAutoBenchmarkStatus().Running
}

// snapshotZapretState records what is currently running so that it can be restored after a benchmark.
func (a *App) snapshotZapretState() zapretState {
	st := zapretState{}
	svcState, _, _ := zapret.GetServiceStatus()
	st.serviceRunning = svcState == "RUNNING"
	if a.runner != nil {
		if status, ok := a.runner.(interface{ ProtectionRequested() bool }); ok {
			st.procRunning = status.ProtectionRequested()
		} else {
			st.procRunning = a.runner.IsRunning()
		}
		st.strategy = a.runner.GetActiveStrategy()
	}
	return st
}

// restoreZapretState brings back the protection that was active before a benchmark stopped it.
// Caller holds engineFilesMu so a repair cannot race with benchmark cleanup.
func (a *App) restoreZapretState(st zapretState) {
	if a.shuttingDown || (!st.serviceRunning && !st.procRunning) {
		return
	}
	logger.Log("[Benchmark] Восстановление Zapret, который работал до тестирования...")
	if st.serviceRunning {
		if err := zapret.StartService(a.binDir); err != nil {
			logger.Log("[Benchmark] Не удалось запустить службу Zapret обратно: %v", err)
		}
		return
	}
	if err := a.startZapret(st.strategy); err != nil {
		logger.Log("[Benchmark] Не удалось восстановить Zapret: %v", err)
	}
}

func (a *App) RunStrategyBenchmark(strategyID string, method string, targetGroup string) (zapret.BenchmarkResult, error) {
	cfg := a.cfg.Clone()
	if strategyID == "" {
		strategyID = cfg.Zapret.Strategy
	}
	if !a.isStrategyForEngine(strategyID, cfg.Zapret.EngineMode) {
		return zapret.BenchmarkResult{}, fmt.Errorf("стратегия недоступна для выбранного ядра: %s", strategyID)
	}
	if method == "" {
		method = "all"
	}
	if targetGroup == "" {
		targetGroup = "all"
	}

	logger.Log("[Benchmark] Запрос тестирования стратегии '%s' (метод: %s, цели: %s)...", strategyID, method, targetGroup)

	// Remember what was running; it is restored when the test is over.
	prev := a.snapshotZapretState()
	defer func() {
		a.engineFilesMu.Lock()
		defer a.engineFilesMu.Unlock()
		a.restoreZapretState(prev)
	}()

	// 1. Обязательно завершаем запущенный до этого запрет перед началом проверки
	if err := a.StopZapret(); err != nil {
		return zapret.BenchmarkResult{}, err
	}
	time.Sleep(300 * time.Millisecond)

	stratName := strategyID
	if a.registry != nil {
		if strat, ok := a.registry.Find(strategyID); ok && strat != nil {
			stratName = strat.Name
		}
	}

	// 2. Временно запускаем проверяемую стратегию. Если winws не стартовал, замер был бы сделан
	// без обхода блокировок и дал бы ложный результат, поэтому тест прерывается с ошибкой.
	logger.Log("[Benchmark] Запуск стратегии '%s' для замера доступности...", stratName)
	if a.runner == nil {
		return zapret.BenchmarkResult{}, fmt.Errorf("process runner is not initialized")
	}
	if err := a.runner.Start(strategyID, a.binDir, a.listsDir, cfg.Zapret.GameFilterMode, cfg.Zapret.GameFilterTCP, cfg.Zapret.GameFilterUDP); err != nil {
		logger.Log("[Benchmark] Стратегия '%s' не запустилась: %v", stratName, err)
		return zapret.BenchmarkResult{}, fmt.Errorf("не удалось запустить стратегию %q: %w", stratName, err)
	}
	time.Sleep(300 * time.Millisecond)

	// 3. Выполняем проверку доступности целей
	if runtime.GOOS == "windows" {
		if err := zapret.CheckBenchmarkEngine(a.runner, strategyID); err != nil {
			return zapret.BenchmarkResult{}, errors.Join(err, a.runner.Stop())
		}
	}
	res := zapret.BenchmarkCurrentStrategy(strategyID, stratName, method, targetGroup)
	if runtime.GOOS == "windows" {
		if err := errors.Join(zapret.CheckBenchmarkEngine(a.runner, strategyID), a.runner.Stop()); err != nil {
			return zapret.BenchmarkResult{}, err
		}
	}

	// Записываем результат проверки в отдельный текстовый файл в папке программы (перезаписывая его)
	reportPath := filepath.Join(a.appDir, "test_results.txt")
	if err := zapret.SaveBenchmarkReport(reportPath, res); err != nil {
		logger.Log("[Benchmark] Ошибка записи отчета в %s: %v", reportPath, err)
	} else {
		logger.Log("[Benchmark] Отчет тестирования стратегии сохранен в: %s", reportPath)
	}

	// 4. Завершаем проверяемую стратегию (прежнее состояние Zapret вернётся через defer)
	logger.Log("[Benchmark] Тест стратегии '%s' завершен (%d/%d доступно).", stratName, res.SuccessCount, res.TotalCount)
	if runtime.GOOS != "windows" {
		_ = a.runner.Stop()
	}
	time.Sleep(200 * time.Millisecond)

	return res, nil
}

func (a *App) StartSingleBenchmark(strategyID string, method string, targetGroup string) error {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	if a.autoBenchmarkActive {
		return fmt.Errorf("выполняется тестирование всех стратегий")
	}

	a.benchMu.Lock()
	if a.benchStatus.Running {
		a.benchMu.Unlock()
		return fmt.Errorf("тестирование стратегии уже выполняется")
	}
	a.benchStatus = SingleBenchmarkStatus{
		Running:    true,
		Done:       false,
		StrategyID: strategyID,
	}
	a.benchMu.Unlock()

	go func() {
		var (
			res zapret.BenchmarkResult
			err error
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("внутренняя ошибка теста: %v", r)
				}
			}()
			res, err = a.RunStrategyBenchmark(strategyID, method, targetGroup)
		}()

		a.benchMu.Lock()
		a.benchStatus.Running = false
		a.benchStatus.Done = true
		if err != nil {
			a.benchStatus.Error = err.Error()
		} else {
			a.benchStatus.Result = &res
		}
		a.benchMu.Unlock()
	}()

	return nil
}

func (a *App) GetSingleBenchmarkStatus() SingleBenchmarkStatus {
	a.benchMu.RLock()
	defer a.benchMu.RUnlock()
	return a.benchStatus
}

func (a *App) StartAutoBenchmark(method, targetGroup, sampleURL string) error {
	var video *zapret.VideoBenchmark
	if (runtime.GOOS == "windows" || runtime.GOOS == "darwin") && targetGroup != "blockcheck" {
		var err error
		video, err = zapret.NewVideoBenchmark(sampleURL)
		if err != nil {
			return err
		}
	}

	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()
	if a.autoBenchmarkActive {
		return fmt.Errorf("выполняется тестирование всех стратегий")
	}
	a.benchMu.RLock()
	singleRunning := a.benchStatus.Running
	a.benchMu.RUnlock()
	if singleRunning {
		return fmt.Errorf("выполняется тестирование одной стратегии")
	}

	cfg := a.cfg.Clone()
	if method == "" {
		method = "all"
	}
	if targetGroup == "" {
		targetGroup = "all"
	}
	logger.Log("[AutoBenchmark] Запрос проверки ВСЕХ стратегий (метод: %s, цели: %s). Остановка активного Zapret перед началом...", method, targetGroup)

	prev := a.snapshotZapretState()
	// Обязательно завершаем запущенный до этого запрет
	strategies := a.GetStrategies(cfg.Zapret.EngineMode)
	if len(strategies) == 0 {
		return fmt.Errorf("нет стратегий для выбранного ядра")
	}
	if err := a.stopZapret(); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	err := zapret.StartAutoBenchmark(a.runner, strategies, a.binDir, a.listsDir, cfg.Zapret.GameFilterMode, cfg.Zapret.GameFilterTCP, cfg.Zapret.GameFilterUDP, method, targetGroup, a.appDir, a.cloudflareBenchmark(), video, func() {
		a.engineFilesMu.Lock()
		defer a.engineFilesMu.Unlock()
		a.autoBenchmarkActive = false
		a.restoreZapretState(prev)
	})
	if err != nil {
		// The benchmark did not start: bring back what we have just stopped.
		a.restoreZapretState(prev)
	} else {
		a.autoBenchmarkActive = true
	}
	return err
}

func (a *App) OpenTestLog() error {
	reportPath := filepath.Join(a.appDir, "test_results.txt")
	if _, err := os.Stat(reportPath); os.IsNotExist(err) {
		return fmt.Errorf("файл отчета test_results.txt еще не создан. Сначала проведите тест.")
	}
	return platform.OpenFile(reportPath)
}

func (a *App) GetTestLog() (string, error) {
	reportPath := filepath.Join(a.appDir, "test_results.txt")
	b, err := os.ReadFile(reportPath)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (a *App) GetAutoBenchmarkStatus() zapret.AutoBenchmarkStatus {
	return zapret.GetAutoBenchmarkStatus()
}

// StopAutoBenchmark прерывает подбор; прежнее состояние Zapret вернёт onFinish из StartAutoBenchmark.
func (a *App) StopAutoBenchmark() {
	logger.Log("[AutoBenchmark] Запрошена остановка подбора стратегий")
	zapret.StopAutoBenchmark()
}

func (a *App) GetLastBenchmark() (*zapret.LastBenchmark, error) {
	return zapret.LoadLastBenchmark(a.appDir)
}

// BenchmarkActivity — короткая сводка для /api/status: главный экран показывает «Подбор · N из M»,
// не опрашивая отдельно статус подбора.
type BenchmarkActivity struct {
	Running bool   `json:"running"`
	Mode    string `json:"mode,omitempty"` // "all" — подбор, "one" — проверка одной стратегии
	Tested  int    `json:"tested"`
	Total   int    `json:"total"`
}

func (a *App) GetBenchmarkActivity() BenchmarkActivity {
	if st := zapret.GetAutoBenchmarkStatus(); st.Running {
		return BenchmarkActivity{Running: true, Mode: "all", Tested: st.TestedCount, Total: st.TotalStrategies}
	}
	if a.isBenchmarkRunning() {
		return BenchmarkActivity{Running: true, Mode: "one"}
	}
	return BenchmarkActivity{}
}

func (a *App) GetTargetsByGroup(group string) []zapret.TargetEndpoint {
	return zapret.GetTargetsByGroup(group)
}

func (a *App) GetIPSetMode() string {
	return zapret.GetIPSetMode(a.listsDir)
}

func (a *App) SetIPSetMode(mode string) error {
	if err := zapret.SetIPSetMode(a.listsDir, mode); err != nil {
		return err
	}
	return a.cfg.Update(func(c *config.Config) {
		c.Zapret.IPSetMode = mode
	})
}

func (a *App) GetDiagnostics() platform.DiagnosticReport {
	report := platform.RunDiagnostics(a.binDir)
	addPlatformDiagnostics(&report)
	return report
}

// Updaters
func (a *App) CheckAppUpdate() (*updater.UpdateCheckResult, error) {
	return updater.CheckAppUpdate(config.DefaultGithubRepo)
}

// StartAssetSync downloads host lists and strategies from upstream in the background.
// It can take longer than an HTTP request is allowed to, so the UI polls GetAssetSyncStatus.
func (a *App) StartAssetSync() error {
	return a.startAssetSync(false)
}

// startAssetSync runs the synchronisation; auto marks the run made on application launch.
func (a *App) startAssetSync(auto bool) error {
	a.syncMu.Lock()
	if a.syncStatus.Running {
		a.syncMu.Unlock()
		return fmt.Errorf("синхронизация уже выполняется")
	}
	a.syncStatus = AssetSyncStatus{Running: true, Auto: auto}
	a.syncMu.Unlock()

	go func() {
		var (
			summary *updater.AssetUpdateSummary
			err     error
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("внутренняя ошибка синхронизации: %v", r)
				}
			}()
			if runtime.GOOS == "darwin" {
				summary, err = updater.UpdateCompatibleAssets(a.listsDir, a.appDir, validateMacAssetCatalog)
			} else {
				summary, err = updater.UpdateCompatibleAssets(a.listsDir, a.appDir)
			}
		}()
		if err == nil && summary != nil && summary.Changed {
			a.reloadAssets()
		}
		engine := a.syncEngineBundle(auto)

		a.syncMu.Lock()
		a.syncStatus.Running = false
		a.syncStatus.Done = true
		a.syncStatus.Engine = engine
		if err != nil {
			a.syncStatus.Error = err.Error()
		} else {
			a.syncStatus.Summary = summary
		}
		a.syncMu.Unlock()
	}()
	return nil
}

func validateMacAssetCatalog(dir string) error {
	file, err := os.Open(filepath.Join(dir, "strategies.json"))
	if err != nil {
		return err
	}
	defer file.Close()
	var catalog struct{ Strategies []zapret.Strategy }
	if err := json.NewDecoder(file).Decode(&catalog); err != nil {
		return err
	}
	for _, strategy := range catalog.Strategies {
		if macdaemon.SupportsStrategy(strategy) {
			return nil
		}
	}
	return fmt.Errorf("в обновлённом каталоге Flowseal нет стратегий для macOS")
}

// reloadAssets applies bases rewritten on disk: strategies are re-read and a fresh
// ipset-all.txt.backup reaches ipset-all.txt in "loaded" mode.
func (a *App) reloadAssets() {
	if a.registry != nil {
		if err := a.registry.Load(); err != nil {
			logger.Log("[Updater] Не удалось перечитать strategies.json: %v", err)
		}
	}
	if err := zapret.SetIPSetMode(a.listsDir, a.cfg.Clone().Zapret.IPSetMode); err != nil {
		logger.Log("[Updater] Не удалось применить режим IPSet после обновления: %v", err)
	}
}

// GetAssetsBackup describes the bases saved before the last update that changed them.
func (a *App) GetAssetsBackup() updater.AssetsBackupInfo {
	return updater.ReadAssetsBackup(a.appDir)
}

// AssetsRollbackResult is what RestoreAssetsBackup reports to the UI.
type AssetsRollbackResult struct {
	Restored     updater.AssetsBackupInfo `json:"restored"`
	AutoDisabled bool                     `json:"auto_disabled"` // auto-update was switched off so the next launch keeps the rollback
}

// RestoreAssetsBackup brings back the saved bases; the replaced ones become the new snapshot.
func (a *App) RestoreAssetsBackup() (AssetsRollbackResult, error) {
	// Holding the lock keeps a synchronisation from starting while files are being restored.
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	if a.syncStatus.Running {
		return AssetsRollbackResult{}, fmt.Errorf("дождитесь окончания обновления баз")
	}
	restored, err := updater.RestoreAssetsBackup(a.listsDir, a.appDir)
	if err != nil {
		logger.Log("[Updater] Откат баз не выполнен: %v", err)
		return AssetsRollbackResult{}, err
	}
	a.reloadAssets()
	res := AssetsRollbackResult{Restored: restored}
	if a.cfg.Clone().App.AutoUpdateAssets {
		if err := a.cfg.Update(func(c *config.Config) { c.App.AutoUpdateAssets = false }); err != nil {
			logger.Log("[Updater] Не удалось выключить автообновление баз: %v", err)
		} else {
			res.AutoDisabled = true
		}
	}
	a.syncStatus = AssetSyncStatus{} // the last sync report no longer describes the files on disk
	logger.Log("[Updater] Базы откатены к сохранённой версии от %s (стратегии %s)",
		restored.SavedAt.Format("02.01.2006 15:04"), restored.Version)
	return res, nil
}

// KillForeignWinws terminates winws.exe processes started from other folders.
func (a *App) KillForeignWinws() int {
	n := platform.KillForeignImages("winws.exe", a.binDir)
	logger.Log("[Diag] Завершено сторонних процессов winws.exe: %d", n)
	return n
}

// OpenNetworkSettings opens the Windows network settings, where DNS is configured.
func (a *App) OpenNetworkSettings() error {
	return platform.OpenNetworkSettings()
}

func (a *App) GetAssetSyncStatus() AssetSyncStatus {
	a.syncMu.RLock()
	defer a.syncMu.RUnlock()
	return a.syncStatus
}

// Lists Editor
func (a *App) ReadList(filename string) (string, error) {
	mgr := zapret.NewListManager(a.listsDir)
	return mgr.ReadRaw(filename)
}

func (a *App) SaveList(filename string, content string) error {
	mgr := zapret.NewListManager(a.listsDir)
	return mgr.WriteRaw(filename, zapret.EnsureNotEmptyUserList(filename, content))
}

// Autostart
func (a *App) SetAutostartApp(enabled bool) error {
	if err := config.SetAppAutostart(enabled); err != nil {
		return err
	}
	return a.cfg.Update(func(c *config.Config) {
		c.App.AutostartApp = enabled
	})
}

func (a *App) RestartAsAdmin() error {
	return platform.RunAsAdmin()
}

func (a *App) FixTCPTimestamps() error {
	return platform.FixTCPTimestamps()
}

// Logs and Diagnostics
func (a *App) GetLogs() []string {
	return logger.GetLines()
}

func (a *App) ClearLogs() error {
	logger.Clear()
	return nil
}

func (a *App) GenerateDebugReport() string {
	var b strings.Builder
	b.WriteString("=== ZAPRETIFY ДИАГНОСТИЧЕСКИЙ ОТЧЕТ ===\n")
	b.WriteString(fmt.Sprintf("Время: %s\n", time.Now().Format("2006-01-02 15:04:05")))
	b.WriteString(fmt.Sprintf("ОС: %s (%s)\n", runtime.GOOS, runtime.GOARCH))
	cfg := a.cfg.Clone()
	if runtime.GOOS == "windows" {
		b.WriteString(fmt.Sprintf("Права администратора: %v\n", platform.IsAdmin()))
		b.WriteString(fmt.Sprintf("Конфигурация: strategy=%s, service_mode=%v, autostart=%v\n",
			cfg.Zapret.Strategy, cfg.Zapret.ServiceMode, cfg.App.AutostartApp))
		svcState, svcStrat, _ := zapret.GetServiceStatus()
		b.WriteString(fmt.Sprintf("Служба zapret: состояние=%s, стратегия=%s\n", svcState, svcStrat))
	} else {
		b.WriteString(fmt.Sprintf("Версия Zapretify: %s\n", config.Version))
		b.WriteString(fmt.Sprintf("Конфигурация: strategy=%s, boot_start=%v, autostart=%v\n",
			cfg.Zapret.Strategy, cfg.Zapret.BootStart, cfg.App.AutostartApp))
		addPlatformReport(&b)
	}
	procRunning := false
	if a.runner != nil {
		procRunning = a.runner.IsRunning()
	}
	b.WriteString(fmt.Sprintf("Процесс runner активен: %v\n", procRunning))

	if runtime.GOOS == "windows" {
		// Query WinDivert driver status
		out, err := platform.OutputHidden("sc", "query", "windivert")
		if err == nil {
			b.WriteString(fmt.Sprintf("\n--- Драйвер WinDivert ---\n%s\n", strings.TrimSpace(string(out))))
		}

		// Query running winws processes
		outProc, _ := platform.OutputHidden("tasklist", "/FI", "IMAGENAME eq winws.exe")
		b.WriteString(fmt.Sprintf("\n--- Процессы winws.exe ---\n%s\n", strings.TrimSpace(string(outProc))))

		// TCP Timestamps & Diagnostics
		diag := platform.RunDiagnostics(a.binDir)
		b.WriteString(fmt.Sprintf("\n--- Диагностика системы ---\nTCP Timestamps OK: %v\nGoodbyeDPI конфликт: %v\nWinDivert файлы: %v\n",
			diag.TCPTimestampsOK, diag.GoodbyeDPIRun, diag.WinDivertExists))
		for _, p := range diag.ForeignWinws {
			b.WriteString(fmt.Sprintf("Сторонний winws.exe: PID %d %s\n", p.PID, p.Path))
		}
		if len(diag.VPNAdapters) > 0 {
			b.WriteString("VPN/TUN адаптеры: " + strings.Join(diag.VPNAdapters, "; ") + "\n")
		}
		if !diag.DNS.Checked {
			b.WriteString("Проверка DNS: зашифрованный DNS недоступен\n")
		}
		for _, d := range diag.DNS.Spoofed {
			b.WriteString(fmt.Sprintf("Подмена DNS: %s — %s (система: %s; DoH: %s)\n",
				d.Domain, d.Reason, strings.Join(d.System, ", "), strings.Join(d.Secure, ", ")))
		}
	}

	b.WriteString("\n--- ПОСЛЕДНИЕ СОБЫТИЯ И ЛОГИ (zapretify.log) ---\n")
	lines := logger.GetLines()
	startIdx := 0
	if len(lines) > 80 {
		startIdx = len(lines) - 80
	}
	for _, l := range lines[startIdx:] {
		b.WriteString(l + "\n")
	}
	b.WriteString("=== КОНЕЦ ОТЧЕТА ===\n")
	return b.String()
}
