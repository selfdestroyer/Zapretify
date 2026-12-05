package macdaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"zapretify/core/zapret"
)

// Network setup of the engine. Unit, addresses and anchor differ from Flowseal's ZapretMac
// (utun50, 10.77.0.x, com.apple/zapret-macos) so the two programs never touch each other's state.
const (
	utunUnit   = 61 // utunws creates utun<unit-1>
	utunName   = "utun60"
	utunLocal  = "10.78.0.1"
	utunPeer   = "10.78.0.2"
	utunLocal6 = "fd7a:7a7a:7a7a::1" // unique local IPv6 pair for the IPv6 route-to
	utunPeer6  = "fd7a:7a7a:7a7a::2"
	pfAnchor   = "com.apple/zapretify" // pf.conf of macOS loads anchors under com.apple/*
	confPath   = "/var/run/zapretify.conf"

	engineStartTimeout = 10 * time.Second
	engineGrace        = 700 * time.Millisecond
	engineStopTimeout  = 3 * time.Second
	routePollInterval  = 2 * time.Second
	maxLogLines        = 30
)

var macAddr = regexp.MustCompile(`^([0-9a-fA-F]{1,2}:){5}[0-9a-fA-F]{1,2}$`)

// engineProc is one running utunws.
type engineProc struct {
	cmd      *exec.Cmd
	done     chan struct{} // closed when the process has exited
	strategy string
	route    routeSnapshot
	pfToken  string
	ipv6     string // how IPv6 is handled, for the status
}

// enginePath is the utunws binary installed with the daemon.
func enginePath(rootDir string) string { return filepath.Join(rootDir, "engine", "utunws") }

// startEngine imports the user's bases, translates the strategy and brings up utunws, utun and pf.
// Called with s.mu held and no engine running.
func (s *Server) startEngine(strategyID, home string, uid int) error {
	if pids := foreignEngines(enginePath(s.RootDir)); len(pids) > 0 {
		return fmt.Errorf("уже работает другой движок utunws (PID %v), например ZapretMac. Остановите его и повторите", pids)
	}

	bases, err := ImportBases(home, UserDataSubdir, s.RootDir, uid)
	if err != nil {
		return err
	}
	var file struct{ Strategies []zapret.Strategy }
	if err := json.Unmarshal(bases.Strategies, &file); err != nil {
		return fmt.Errorf("strategies.json: %w", err)
	}
	var raw string
	found := false
	for _, st := range file.Strategies {
		if st.ID == strategyID {
			raw, found = st.RawArgs, true
			break
		}
	}
	if !found {
		return fmt.Errorf("стратегия %q не найдена", strategyID)
	}
	cfg, err := zapret.TranslateForUtunws(raw, bases.BinDir, bases.ListsDir)
	if err != nil {
		return err
	}
	if err := ValidateEngineArgs(cfg.Args, bases.ListsDir, bases.BinDir); err != nil {
		return err
	}
	if _, err := PFRules("lo0", utunName, utunPeer, utunPeer6, cfg.TCPPorts, cfg.UDPPorts); err != nil {
		return err
	}
	if err := os.WriteFile(confPath, []byte(zapret.WriteUtunwsConfig(cfg.Args)), 0600); err != nil {
		return err
	}
	s.tcpPorts, s.udpPorts = cfg.TCPPorts, cfg.UDPPorts
	return s.launch(strategyID)
}

// launch starts utunws for the config already written to confPath and routes traffic to it.
func (s *Server) launch(strategyID string) error {
	route, err := currentRoute(true)
	if err != nil {
		return err
	}
	return s.launchOnRoute(strategyID, route)
}

func (s *Server) launchOnRoute(strategyID string, route routeSnapshot) error {
	cmd := exec.Command(enginePath(s.RootDir), "@"+confPath)
	cmd.Env = []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"ZAPRET_IFACE=" + route.iface,
		"ZAPRET_GATEWAY_MAC=" + route.gatewayMAC,
		"ZAPRET_GATEWAY6_MAC=" + route.gateway6MAC,
		"ZAPRET_UTUN_UNIT=" + strconv.Itoa(utunUnit),
	}
	s.log.reset()
	cmd.Stdout = s.log
	cmd.Stderr = s.log
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запуск utunws: %w", err)
	}
	p := &engineProc{cmd: cmd, done: make(chan struct{}), strategy: strategyID, route: route}
	go func() {
		err := cmd.Wait()
		close(p.done)
		s.engineExited(p, err)
	}()

	fail := func(err error) error {
		s.teardown(p)
		if tail := s.log.tail(5); len(tail) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.Join(tail, " | "))
		}
		return err
	}
	if err := waitInterface(utunName, p.done); err != nil {
		return fail(err)
	}
	if err := run("/sbin/ifconfig", utunName, utunLocal, utunPeer, "netmask", "255.255.255.255", "up"); err != nil {
		return fail(err)
	}
	// IPv6 goes through the engine as well when the network has it; if the address cannot be set,
	// the bypass still works for IPv4 and the status says why IPv6 is left out.
	peer6 := ""
	switch {
	case route.gateway6MAC == "":
		p.ipv6 = "в сети нет, перехватывается только IPv4"
	default:
		if err := run("/sbin/ifconfig", utunName, "inet6", utunLocal6, utunPeer6, "prefixlen", "128"); err != nil {
			p.ipv6 = fmt.Sprintf("не перенаправляется: %v", err)
		} else {
			peer6 = utunPeer6
			p.ipv6 = "перехватывается через движок"
		}
	}
	s.logf("IPv6: %s", p.ipv6)
	rules, err := PFRules(route.iface, utunName, utunPeer, peer6, s.tcpPorts, s.udpPorts)
	if err != nil {
		return fail(err)
	}
	if p.pfToken, err = pfEnable(); err != nil {
		return fail(err)
	}
	if err := runInput(rules, "/sbin/pfctl", "-a", pfAnchor, "-f", "-"); err != nil {
		return fail(fmt.Errorf("правила pf: %w", err))
	}
	select {
	case <-p.done:
		return fail(errors.New("utunws завершился сразу после запуска"))
	case <-time.After(engineGrace):
	}

	s.proc = p
	s.lastExit = ""
	s.note = ""
	if route.vpn != "" {
		s.note = fmt.Sprintf("Активен VPN (%s): обход работает только для сайтов, которые идут мимо VPN", route.vpn)
		s.logf("%s", s.note)
	}
	go s.watchRoute(p)
	return nil
}

// teardown removes pf rules, releases pf and stops the process. Safe to call more than once.
func (s *Server) teardown(p *engineProc) {
	_ = run("/sbin/pfctl", "-a", pfAnchor, "-F", "all")
	if p.pfToken != "" {
		_ = run("/sbin/pfctl", "-X", p.pfToken)
		p.pfToken = ""
	}
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(engineStopTimeout):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}
}

// stopEngine stops the running engine. Called with s.mu held.
func (s *Server) stopEngine() {
	if s.proc == nil {
		return
	}
	p := s.proc
	s.proc = nil // engineExited sees that the exit was requested
	s.teardown(p)
}

// engineExited is called when utunws ends; an exit nobody asked for removes pf rules so the
// traffic is not sent to a dead interface.
func (s *Server) engineExited(p *engineProc, err error) {
	route, routeErr := currentRoute(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p {
		return
	}
	s.proc = nil
	s.teardown(p)
	msg := "utunws завершился"
	if err != nil {
		msg += ": " + err.Error()
	}
	s.lastExit = msg
	s.logf("%s", msg)
	if routeErr != nil || route.changedFrom(p.route) {
		s.queueRecovery(p.strategy)
	}
}

// watchRoute monitors the interface and gateways used by this exact engine instance.
func (s *Server) watchRoute(p *engineProc) {
	t := time.NewTicker(routePollInterval)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-t.C:
		}
		route, err := currentRoute(false)
		if err == nil && !route.changedFrom(p.route) {
			continue
		}

		s.mu.Lock()
		if s.proc == p {
			s.logf("сеть изменилась, ожидаю восстановления стратегии %q", p.strategy)
			s.stopEngine()
			s.queueRecovery(p.strategy)
		}
		s.mu.Unlock()
		return
	}
}

type networkRecovery struct {
	strategy string
	cancel   context.CancelFunc
}

// queueRecovery is called after the old process has stopped, with s.mu held.
func (s *Server) queueRecovery(strategy string) {
	ctx, cancel := context.WithCancel(context.Background())
	recovery := &networkRecovery{strategy: strategy, cancel: cancel}
	s.recovery = recovery
	go s.recoverRoute(ctx, recovery)
}

// cancelRecovery is called with s.mu held before an explicit start, stop or daemon shutdown.
func (s *Server) cancelRecovery() {
	if s.recovery != nil {
		s.recovery.cancel()
		s.recovery = nil
	}
}

func (s *Server) recoverRoute(ctx context.Context, recovery *networkRecovery) {
	defer recovery.cancel()
	retryRoute(ctx, waitForRecovery, func() (bool, bool) {
		// Network discovery may take a moment. Let explicit commands cancel recovery during it.
		route, err := currentRoute(true)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.recovery != recovery || ctx.Err() != nil {
			return false, true
		}
		if err != nil {
			s.lastExit = err.Error()
			return false, false
		}
		if pids := foreignEngines(enginePath(s.RootDir)); len(pids) > 0 {
			s.lastExit = "запущен другой движок utunws"
			return true, false
		}
		if err := s.launchOnRoute(recovery.strategy, route); err != nil {
			s.lastExit = "восстановление после смены сети: " + err.Error()
			s.logf("%s", s.lastExit)
			return true, false
		}
		s.recovery = nil
		s.logf("обход восстановлен после смены сети")
		return true, true
	})
}

func currentRoute(resolveMAC bool) (routeSnapshot, error) {
	iface, gateway, vpn, err := defaultRoute()
	if err != nil {
		return routeSnapshot{}, err
	}
	if link, err := net.InterfaceByName(iface); err != nil || link.Flags&net.FlagUp == 0 || link.Flags&net.FlagRunning == 0 {
		return routeSnapshot{}, fmt.Errorf("сетевой интерфейс %s неактивен", iface)
	}
	gwMAC, err := neighborMAC(gateway, iface, resolveMAC)
	if err != nil && resolveMAC {
		return routeSnapshot{}, err
	}
	gw6, mac6 := gateway6(iface)
	return routeSnapshot{iface: iface, gateway: gateway, gatewayMAC: gwMAC, gateway6: gw6, gateway6MAC: mac6, vpn: vpn}, nil
}

// cleanupStale removes what a crashed daemon may have left: our pf rules and our utunws.
func cleanupStale(rootDir string) {
	_ = run("/sbin/pfctl", "-a", pfAnchor, "-F", "all")
	_ = run("/usr/bin/pkill", "-TERM", "-f", "^"+regexp.QuoteMeta(enginePath(rootDir))+" ")
}

// foreignEngines lists utunws processes that are not ours (ZapretMac and the like).
func foreignEngines(ours string) []int {
	out, err := exec.Command("/usr/bin/pgrep", "-x", "utunws").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		args, _ := exec.Command("/bin/ps", "-o", "args=", "-p", f).Output()
		if !strings.HasPrefix(strings.TrimSpace(string(args)), ours+" ") {
			pids = append(pids, pid)
		}
	}
	return pids
}

// vpnProbes are public addresses from different /8 blocks: VPN clients in TUN mode keep the default
// route on the physical interface and add split routes (1/8, 2/7, 4/6, 8/7, …) that cover everything.
var vpnProbes = []string{"1.1.1.1", "8.8.8.8", "77.88.8.8", "142.250.0.1"}

// defaultRoute returns the physical interface and gateway the engine sends packets to, and the VPN
// interface that carries part of the traffic, if any. pf only diverts traffic leaving through iface,
// so whatever the VPN routes stays in the VPN and only the direct traffic is processed.
func defaultRoute() (iface, gateway, vpn string, err error) {
	iface, gateway, err = routeTo("default")
	if err != nil {
		return "", "", "", fmt.Errorf("нет маршрута по умолчанию: %w", err)
	}
	if iface == "" || gateway == "" {
		return "", "", "", errors.New("нет маршрута по умолчанию")
	}
	if isTunnelIface(iface) {
		return "", "", "", fmt.Errorf("весь трафик идёт через VPN (%s), обходить нечего; выключите VPN или его режим TUN", iface)
	}
	for _, ip := range vpnProbes {
		if via, _, err := routeTo(ip); err == nil && via != "" && via != iface {
			vpn = via
			break
		}
	}
	return iface, gateway, vpn, nil
}

func routeTo(dst string) (iface, gateway string, err error) {
	out, err := exec.Command("/sbin/route", "-n", "get", dst).Output()
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch k {
		case "interface":
			iface = strings.TrimSpace(v)
		case "gateway":
			gateway = strings.TrimSpace(v)
		}
	}
	return iface, gateway, nil
}

func isTunnelIface(name string) bool {
	return strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "ppp") || strings.HasPrefix(name, "ipsec")
}

func neighborMAC(gateway, iface string, refresh bool) (string, error) {
	if refresh {
		_ = exec.Command("/sbin/ping", "-c", "1", "-t", "1", gateway).Run()
	}
	out, _ := exec.Command("/usr/sbin/arp", "-n", "-i", iface, gateway).Output()
	// "? (10.1.52.1) at 0:11:22:33:44:55 on en0 ifscope [ethernet]"
	f := strings.Fields(string(out))
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "at" && macAddr.MatchString(f[i+1]) {
			return f[i+1], nil
		}
	}
	return "", fmt.Errorf("не удалось узнать MAC-адрес шлюза %s", gateway)
}

func gateway6(iface string) (gateway, mac string) {
	out, err := exec.Command("/sbin/route", "-n", "get", "-inet6", "default").Output()
	if err != nil {
		return "", ""
	}
	var routeIface string
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			switch k {
			case "gateway":
				gateway = strings.TrimSpace(v)
			case "interface":
				routeIface = strings.TrimSpace(v)
			}
		}
	}
	if gateway == "" || routeIface != iface {
		return "", ""
	}
	out, _ = exec.Command("/usr/sbin/ndp", "-n", gateway).Output()
	for _, f := range strings.Fields(string(out)) {
		if macAddr.MatchString(f) {
			return gateway, f
		}
	}
	return gateway, ""
}

func waitInterface(name string, exited <-chan struct{}) error {
	deadline := time.Now().Add(engineStartTimeout)
	for time.Now().Before(deadline) {
		if exec.Command("/sbin/ifconfig", name).Run() == nil {
			return nil
		}
		select {
		case <-exited:
			return errors.New("utunws завершился до создания интерфейса")
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("интерфейс %s не появился за %s", name, engineStartTimeout)
}

// pfEnable takes a reference on pf (enabling it if needed); pfctl -X with the token releases it.
func pfEnable() (string, error) {
	out, err := exec.Command("/sbin/pfctl", "-E").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("pfctl -E: %v: %s", err, bytes.TrimSpace(out))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Token" {
			return strings.TrimSpace(v), nil
		}
	}
	return "", nil
}

func run(name string, args ...string) error { return runInput("", name, args...) }

func runInput(stdin, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", name, err, bytes.TrimSpace(out))
	}
	return nil
}

// ringLog keeps the last engine output lines and mirrors them to the daemon's stderr (launchd log).
type ringLog struct {
	mu    sync.Mutex
	buf   []byte
	lines []string
}

func (l *ringLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = os.Stderr.Write(b)
	l.buf = append(l.buf, b...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimRight(string(l.buf[:i]), "\r"); line != "" {
			l.lines = append(l.lines, line)
			if len(l.lines) > maxLogLines {
				l.lines = l.lines[len(l.lines)-maxLogLines:]
			}
		}
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 64<<10 {
		l.buf = nil
	}
	return len(b), nil
}

func (l *ringLog) reset() {
	l.mu.Lock()
	l.buf, l.lines = nil, nil
	l.mu.Unlock()
}

func (l *ringLog) tail(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.lines) {
		n = len(l.lines)
	}
	return append([]string(nil), l.lines[len(l.lines)-n:]...)
}
