package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"zapretify/core/config"
	"zapretify/core/zapret"
)

func TestStrategyProfileKeepsSelectionAndSavedProfilesSeparate(t *testing.T) {
	cfg, err := config.LoadFile(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Zapret.EngineMode, cfg.Zapret.Strategy = "combined", "general"
	cfg.Zapret.Profiles, cfg.Zapret.ActiveProfile = nil, ""
	engine := &fakeEngine{}
	registry := &zapret.StrategyRegistry{}
	if err := registry.Load(); err != nil {
		t.Fatal(err)
	}
	app := &App{cfg: cfg, runner: engine, registry: registry}
	profile := config.StrategyProfile{Name: " Дом ", Note: "Гостевая сеть", Strategy: "general (ALT)"}
	created, err := app.changeStrategyProfile(profileRequest{"save", profile})
	if err != nil {
		t.Fatal(err)
	}
	saved := created.Profiles[0]
	if saved.Name != "Дом" || saved.ID == "" || created.Strategy != "general" || created.ActiveProfile != "" {
		t.Fatalf("creating a profile changed the global selection: %+v", created)
	}

	selected, err := app.changeStrategyProfile(profileRequest{"select", saved})
	if err != nil {
		t.Fatal(err)
	}
	if engine.IsRunning() || selected.Strategy != saved.Strategy || selected.ActiveProfile != saved.ID {
		t.Fatalf("selecting a profile should save its strategy and leave Zapret off: %+v", selected)
	}

	stale := cfg.Clone()
	stale.Zapret.Profiles = nil
	stale.Zapret.ActiveProfile = "fabricated"
	if err := app.SaveConfig(stale); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Clone().Zapret; len(got.Profiles) != 1 || got.ActiveProfile != saved.ID {
		t.Fatalf("a general settings request overwrote profile data: %+v", got)
	}
	if err := app.ApplyZapretStrategy("general"); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Clone().Zapret; got.ActiveProfile != "" || got.Profiles[0] != saved || engine.IsRunning() {
		t.Fatalf("global selection overwrote a profile or launched Zapret: %+v", got)
	}

	reloaded := cfg.Clone()
	if err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Zapret.Profiles) != 1 || reloaded.Zapret.Profiles[0] != saved {
		t.Fatalf("profile did not persist: %+v", reloaded.Zapret.Profiles)
	}
}

type profileTestEngine struct {
	fakeEngine
	failOn string
}

func (e *profileTestEngine) Start(strategyID, binDir, listsDir, filterMode, tcp, udp string) error {
	if strategyID == e.failOn {
		return errors.New("test engine startup failed")
	}
	return e.fakeEngine.Start(strategyID, binDir, listsDir, filterMode, tcp, udp)
}

func TestEditingSelectedProfileRestoresStateOnEngineFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows restart path controls the real system service")
	}
	dir := t.TempDir()
	cfg, err := config.LoadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	saved := config.StrategyProfile{ID: "home", Name: "Дом", Strategy: "general"}
	if err := cfg.Update(func(c *config.Config) {
		c.Zapret.EngineMode, c.Zapret.Strategy = "combined", saved.Strategy
		c.Zapret.Profiles, c.Zapret.ActiveProfile = []config.StrategyProfile{saved}, saved.ID
	}); err != nil {
		t.Fatal(err)
	}
	engine := &profileTestEngine{fakeEngine: fakeEngine{running: true, strategy: "general"}, failOn: "general (ALT)"}
	registry := &zapret.StrategyRegistry{}
	if err := registry.Load(); err != nil {
		t.Fatal(err)
	}
	app := &App{cfg: cfg, runner: engine, registry: registry, binDir: dir, listsDir: dir}
	edited := saved
	edited.Strategy = engine.failOn
	_, err = app.changeStrategyProfile(profileRequest{"save", edited})
	if err == nil || !strings.Contains(err.Error(), "test engine startup failed") {
		t.Fatalf("want engine startup error, got %v", err)
	}
	got := cfg.Clone().Zapret
	if !engine.IsRunning() || engine.GetActiveStrategy() != saved.Strategy ||
		got.Strategy != saved.Strategy || got.ActiveProfile != saved.ID || got.Profiles[0] != saved {
		t.Fatalf("failed change did not restore the previous profile and engine: %+v", got)
	}
}

func TestProfileAPIRejectsInvalidRequests(t *testing.T) {
	app := &App{cfg: config.DefaultConfig()}
	for _, body := range []string{
		`{"action":"save","unknown":true}`,
		`{"action":"save"}{}`,
		`{"action":"select","id":"missing"}`,
		`{"action":"save","name":"Дом","strategy":"../../winws"}`,
		`{"note":"` + strings.Repeat("x", 4096) + `"}`,
	} {
		rec := httptest.NewRecorder()
		app.handleStrategyProfiles(rec, httptest.NewRequest(http.MethodPost, "/api/zapret/profiles", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest || !json.Valid(rec.Body.Bytes()) {
			t.Errorf("expected a JSON error with HTTP 400, got %d: %s", rec.Code, rec.Body.String())
		}
	}
}
