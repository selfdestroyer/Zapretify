package zapret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZapret2Bundle(t *testing.T) {
	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	listsDir := filepath.Join(t.TempDir(), "списки с пробелами")
	strategies, err := loadZapret2Strategies(binDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(strategies) != 24 {
		t.Fatalf("got %d zapret2 strategies, want 24", len(strategies))
	}

	ids := make(map[string]bool)
	for _, strategy := range strategies {
		if !strategy.UsesZapret2() || ids[strategy.ID] {
			t.Fatalf("invalid or duplicate strategy ID %q", strategy.ID)
		}
		ids[strategy.ID] = true
		exe, workDir, args := strategy.processCommand(binDir, listsDir, "tcp", "1000-1200", "")
		if filepath.Base(exe) != "winws2.exe" || filepath.Dir(exe) != workDir {
			t.Fatalf("%s: wrong executable or working directory", strategy.ID)
		}
		if _, err := os.Stat(exe); err != nil {
			t.Fatal(err)
		}
		luaCount := 0
		listCount := 0
		for _, arg := range args {
			switch {
			case strings.Contains(arg, "%"), arg == "^":
				t.Errorf("%s: unexpanded argument %q", strategy.ID, arg)
			case strings.HasPrefix(arg, "--lua-init=@"):
				luaCount++
				if _, err := os.Stat(strings.TrimPrefix(arg, "--lua-init=@")); err != nil {
					t.Errorf("%s: missing Lua file: %v", strategy.ID, err)
				}
			case strings.Contains(arg, listsDir):
				listCount++
			}
		}
		if luaCount < 3 || listCount == 0 {
			t.Errorf("%s: expected Lua files and list paths as complete arguments", strategy.ID)
		}
	}
}

func TestLegacyProcessCommand(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "legacy bin")
	strategy := Strategy{ID: "general", RawArgs: "--wf-tcp=443"}
	exe, workDir, args := strategy.processCommand(binDir, "lists", "disabled", "", "")
	if exe != filepath.Join(binDir, "winws.exe") || workDir != binDir || len(args) != 1 || args[0] != strategy.RawArgs {
		t.Fatalf("unexpected legacy command %q %q %v", exe, workDir, args)
	}
}
