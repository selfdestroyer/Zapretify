package zapret

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const zapret2Version = "2.0.0"

var ErrZapret2Service = errors.New("стратегии Zapret 2 пока доступны только в обычном режиме запуска")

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

func (s Strategy) processCommand(binDir, listsDir, gameMode, gameTCP, gameUDP string) (exe, workDir string, args []string) {
	name := "winws.exe"
	raw := s.RawArgs
	if s.UsesZapret2() {
		root := zapret2Dir(binDir)
		binDir = filepath.Join(root, "bin")
		name = "winws2.exe"
		luaDir := filepath.Join(root, "lua") + string(filepath.Separator)
		raw = strings.NewReplacer(
			"%LUA%", luaDir,
			"%YoutubeWSOptions%", "",
			"%YoutubeWSProfile%", "",
		).Replace(raw)
	}

	return filepath.Join(binDir, name), binDir, BuildArgs(raw, binDir, listsDir, gameMode, gameTCP, gameUDP)
}
