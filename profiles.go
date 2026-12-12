package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zapretify/core/config"
)

var errProfileInput = errors.New("проверьте название, заметку и выбранную стратегию")
var errProfileMissing = errors.New("профиль не найден")

type profileRequest struct {
	Action string `json:"action"`
	config.StrategyProfile
}

type profileState struct {
	Profiles      []config.StrategyProfile `json:"profiles"`
	ActiveProfile string                   `json:"active_profile"`
	Strategy      string                   `json:"strategy"`
}

func (a *App) changeStrategyProfile(req profileRequest) (profileState, error) {
	a.engineFilesMu.Lock()
	defer a.engineFilesMu.Unlock()

	before := a.cfg.Clone().Zapret
	next := before
	next.Profiles = slices.Clone(before.Profiles)
	index := slices.IndexFunc(next.Profiles, func(p config.StrategyProfile) bool { return p.ID == req.ID })
	if req.ID != "" && index < 0 {
		return profileState{}, errProfileMissing
	}

	switch req.Action {
	case "select":
		if index < 0 {
			return profileState{}, errProfileMissing
		}
		next.ActiveProfile, next.Strategy = req.ID, next.Profiles[index].Strategy
		if err := a.applyZapretSelection(before, next); err != nil {
			return profileState{}, err
		}
	case "save":
		profile := req.StrategyProfile
		profile.Name, profile.Note = strings.TrimSpace(profile.Name), strings.TrimSpace(profile.Note)
		if a.registry == nil || profile.Strategy == "" || !a.isStrategyForEngine(profile.Strategy, before.EngineMode) {
			return profileState{}, errZapretInvalidSelection
		}
		if profile.Name == "" || !validProfileText(profile.Name, 48) || !validProfileText(profile.Note, 100) {
			return profileState{}, errProfileInput
		}
		if index < 0 {
			profile.ID = rand.Text()
			next.Profiles = append(next.Profiles, profile)
		} else {
			next.Profiles[index] = profile
		}
		if index >= 0 && profile.ID == before.ActiveProfile && profile.Strategy != before.Strategy {
			next.Strategy = profile.Strategy
			if err := a.applyZapretSelection(before, next); err != nil {
				return profileState{}, err
			}
		} else if err := a.cfg.Update(func(c *config.Config) { c.Zapret.Profiles = next.Profiles }); err != nil {
			return profileState{}, err
		}
	default:
		return profileState{}, errProfileInput
	}
	return profileState{next.Profiles, next.ActiveProfile, next.Strategy}, nil
}

func validProfileText(s string, maxRunes int) bool {
	return utf8.RuneCountInString(s) <= maxRunes && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (a *App) handleStrategyProfiles(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req profileRequest
	if decoder.Decode(&req) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		badRequest(w, "Некорректный запрос профиля")
		return
	}
	state, err := a.changeStrategyProfile(req)
	switch {
	case errors.Is(err, errProfileInput), errors.Is(err, errProfileMissing), errors.Is(err, errZapretInvalidSelection):
		badRequest(w, err.Error())
	case err != nil:
		serverError(w, err.Error())
	default:
		writeJSON(w, state)
		TriggerTrayUpdate()
	}
}
