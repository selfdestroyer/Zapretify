package macdaemon

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"zapretify/core/zapret"
)

// allowedOptions are the utunws options the daemon passes on. The engine runs as root, so a strategy
// from the user's strategies.json must not be able to use anything else (for example --debug=@file
// would make root write to any file). A new Flowseal strategy with an unknown option fails to start
// with a clear error instead; the option is added here after checking what it does.
var allowedOptions = map[string]bool{
	"--new":                             true,
	"--filter-l3":                       true,
	"--filter-l7":                       true,
	"--filter-tcp":                      true,
	"--filter-udp":                      true,
	"--hostlist":                        true,
	"--hostlist-domains":                true,
	"--hostlist-exclude":                true,
	"--hostlist-exclude-domains":        true,
	"--ipset":                           true,
	"--ipset-exclude":                   true,
	"--ip-id":                           true,
	"--dpi-desync":                      true,
	"--dpi-desync-any-protocol":         true,
	"--dpi-desync-badseq-increment":     true,
	"--dpi-desync-cutoff":               true,
	"--dpi-desync-fake-discord":         true,
	"--dpi-desync-fake-http":            true,
	"--dpi-desync-fake-quic":            true,
	"--dpi-desync-fake-stun":            true,
	"--dpi-desync-fake-tls":             true,
	"--dpi-desync-fake-tls-mod":         true,
	"--dpi-desync-fake-unknown":         true,
	"--dpi-desync-fake-unknown-udp":     true,
	"--dpi-desync-fakedsplit-pattern":   true,
	"--dpi-desync-fooling":              true,
	"--dpi-desync-hostfakesplit-mod":    true,
	"--dpi-desync-repeats":              true,
	"--dpi-desync-split-pos":            true,
	"--dpi-desync-split-seqovl":         true,
	"--dpi-desync-split-seqovl-pattern": true,
}

// plainValue is what a non-path option value may contain: numbers, words, lists, hex, "!" and
// key=value modifiers (--dpi-desync-fake-tls-mod=rnd,sni=www.google.com). utunws splits its @file
// with wordexp, so nothing it would expand ($, *, ?, ~, quotes, spaces) is allowed.
var plainValue = regexp.MustCompile(`^[A-Za-z0-9_.:,!+=-]*$`)

// pathValue is what a file path may contain. The daemon's folders have spaces ("Application Support"),
// which the config file quotes; quotes, $, *, ~ and the like would be expanded by wordexp.
var pathValue = regexp.MustCompile(`^/[A-Za-z0-9 _./-]+$`)

// ValidateEngineArgs checks translated strategy arguments before they reach the root engine:
// only allowed options, and every path inside one of dirs (the daemon's own lists/ and bin/).
func ValidateEngineArgs(args []string, dirs ...string) error {
	if len(args) == 0 {
		return fmt.Errorf("пустая стратегия")
	}
	for _, a := range args {
		name, value, hasValue := strings.Cut(a, "=")
		if !allowedOptions[name] {
			return fmt.Errorf("опция %q не разрешена для движка", name)
		}
		if !hasValue {
			continue
		}
		if strings.Contains(value, "/") {
			if !pathValue.MatchString(value) || !insideDirs(value, dirs) {
				return fmt.Errorf("путь %q вне папок Zapretify", value)
			}
			continue
		}
		if !plainValue.MatchString(value) {
			return fmt.Errorf("недопустимое значение в %q", a)
		}
	}
	return nil
}

func insideDirs(p string, dirs []string) bool {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return false
	}
	for _, d := range dirs {
		if strings.HasPrefix(p, filepath.Clean(d)+"/") {
			return true
		}
	}
	return false
}

// PFRules builds the pf anchor that sends the strategy's ports to the engine interface.
// Only traffic leaving through iface (the physical interface, not a VPN tunnel) and only traffic of
// regular users is routed (user > root): the engine itself and system daemons are not.
// With peer6 set, IPv6 is routed too: sites like YouTube are reached over IPv6 where the provider
// has it, and that traffic would otherwise pass the engine by.
func PFRules(iface, utun, peer, peer6 string, tcpPorts, udpPorts []string) (string, error) {
	var b strings.Builder
	families := []struct{ af, peer string }{{"inet", peer}}
	if peer6 != "" {
		families = append(families, struct{ af, peer string }{"inet6", peer6})
	}
	for _, r := range []struct {
		proto string
		ports []string
	}{{"tcp", tcpPorts}, {"udp", udpPorts}} {
		if len(r.ports) == 0 {
			continue
		}
		list, err := pfPortList(r.ports)
		if err != nil {
			return "", err
		}
		for _, f := range families {
			fmt.Fprintf(&b, "pass out quick on %s route-to (%s %s) %s proto %s from any to any port {%s} user { >root } no state\n",
				iface, utun, f.peer, f.af, r.proto, list)
		}
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("в стратегии нет портов для перехвата")
	}
	return b.String(), nil
}

// pfPortList turns winws ports ("443", "50000-50100") into pf syntax ("443,50000:50100").
func pfPortList(ports []string) (string, error) {
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		lo, hi, isRange := strings.Cut(p, "-")
		a, err1 := strconv.Atoi(lo)
		b := a
		var err2 error
		if isRange {
			b, err2 = strconv.Atoi(hi)
		}
		if err1 != nil || err2 != nil || a < 1 || b > 65535 || a > b {
			return "", fmt.Errorf("неверный порт %q", p)
		}
		if isRange {
			out = append(out, fmt.Sprintf("%d:%d", a, b))
		} else {
			out = append(out, strconv.Itoa(a))
		}
	}
	return strings.Join(out, ","), nil
}

// SupportsStrategy uses the same translator and validation as the privileged daemon.
func SupportsStrategy(strategy zapret.Strategy) bool {
	binDir, listsDir := filepath.Join(RootDir, "bin"), filepath.Join(RootDir, "lists")
	_, err := translateStrategy(strategy.RawArgs, binDir, listsDir)
	return err == nil
}

func translateStrategy(raw, binDir, listsDir string) (zapret.UtunwsConfig, error) {
	cfg, err := zapret.TranslateForUtunws(raw, binDir, listsDir)
	if err != nil {
		return cfg, err
	}
	if err := ValidateEngineArgs(cfg.Args, listsDir, binDir); err != nil {
		return cfg, err
	}
	_, err = PFRules("lo0", "utun60", "192.0.2.1", "2001:db8::1", cfg.TCPPorts, cfg.UDPPorts)
	return cfg, err
}
