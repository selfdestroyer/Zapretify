package zapret

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const zapret2Version = "2.0.0"

func (s Strategy) SupportsEngine(mode string) bool {
	switch mode {
	case "zapret1":
		return !s.UsesZapret2()
	case "zapret2":
		return s.UsesZapret2()
	default:
		return true
	}
}

func zapret2Dir(binDir string) string {
	return filepath.Join(binDir, "zapret2", zapret2Version)
}

func (s Strategy) UsesZapret2() bool {
	return strings.HasPrefix(s.ID, "zapret2/")
}

func loadZapret2Strategies(binDir string) ([]Strategy, error) {
	data, err := os.ReadFile(filepath.Join(zapret2Dir(binDir), "strategies.json"))
	if err != nil {
		return nil, err
	}
	var catalog struct {
		Version    string     `json:"version"`
		Strategies []Strategy `json:"strategies"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, err
	}
	if catalog.Version != zapret2Version || len(catalog.Strategies) == 0 {
		return nil, fmt.Errorf("несовместимый каталог стратегий Zapret 2")
	}
	for _, strategy := range catalog.Strategies {
		if !strategy.UsesZapret2() || strategy.RawArgs == "" {
			return nil, fmt.Errorf("некорректная стратегия Zapret 2: %q", strategy.ID)
		}
	}
	return catalog.Strategies, nil
}

func (s Strategy) processCommand(binDir, listsDir, gameMode, gameTCP, gameUDP, youtubeWS string) (exe, workDir string, args []string) {
	name := "winws.exe"
	raw := s.RawArgs
	if s.UsesZapret2() {
		root := zapret2Dir(binDir)
		binDir = filepath.Join(root, "bin")
		name = "winws2.exe"
		luaDir := filepath.Join(root, "lua") + string(filepath.Separator)
		options, profile := youtubeWSArgs(youtubeWS)
		raw = strings.NewReplacer(
			"%YoutubeWSOptions%", options,
			"%YoutubeWSProfile%", profile,
		).Replace(raw)
		raw = strings.ReplaceAll(raw, "%LUA%", luaDir)
	}

	return filepath.Join(binDir, name), binDir, BuildArgs(raw, binDir, listsDir, gameMode, gameTCP, gameUDP)
}

func youtubeWSArgs(mode string) (options, profile string) {
	var actions string
	switch mode {
	case "ws-fake":
		actions = "--lua-desync=fake:blob=gz:tcp_seq=-10000:tcp_ack=-66000:ip_id=zero:repeats=5 --lua-desync=multidisorder:pos=1,midsld:ip_id=zero"
	case "ws-disorder2":
		actions = "--lua-desync=multidisorder:pos=1,sld+2,midsld+2,endhost-3:ip_id=zero"
	case "ws-disorder", "":
		actions = "--lua-desync=multidisorder:pos=1,midsld-1:ip_id=zero"
	default:
		return "", ""
	}
	options = `--wf-tcp-empty=1 --ipcache-hostname=1 --lua-init=@"%LUA%wssize-compensate.lua" --lua-init=@"%LUA%wssize-retry.lua"`
	if mode == "ws-fake" {
		options += " --blob=gz:0x00000000"
	}
	profile = "--name=GooglevideoWS --filter-tcp=443 --hostlist-domains=googlevideo.com --payload=all " +
		"--in-range=-s1 --lua-desync=wssize_first_retry --lua-desync=wssize_compensate --in-range=x " +
		"--lua-desync=wssize:wsize=1:scale=1 --payload=tls_client_hello " + actions + " --new"
	return options, profile
}
