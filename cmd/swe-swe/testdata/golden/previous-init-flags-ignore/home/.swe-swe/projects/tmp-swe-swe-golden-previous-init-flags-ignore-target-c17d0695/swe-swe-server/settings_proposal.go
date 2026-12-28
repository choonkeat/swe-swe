package main

// The Assistant changes settings by preparing a change; the user applies it
// with a click (tasks/2026-12-28-assistant-settings-and-localstorage-encryption.md).
//
// Most settings live in one browser's localStorage, which the server cannot
// reach. So the Assistant gets a link, and the browser that opens it makes the
// change after showing the old and the new value.
//
// Secrets are not settings here: no tool returns or takes one. The labels the
// user reads are ours, so an agent cannot argue its case in the dialog.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	settingsProposalAPI = "/api/settings/proposal/"
	settingsProposalTTL = time.Hour
	settingsProposalMax = 50 // kept in memory; the oldest goes first

	machineNameSetting = "machine_name"
)

// proposableSetting is one the Assistant may prepare. The ids are also in
// static/modules/settings-change.js, which writes the browser ones.
type proposableSetting struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	KeptIn  string `json:"keptIn"` // "browser" or "server"
	Allowed string `json:"allowed"`
	// Value is only known for a setting kept on the server.
	Value string `json:"value,omitempty"`

	clean func(string) (string, error)
}

var (
	settingsColorRE    = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	settingsUsernameRE = regexp.MustCompile(`^[a-zA-Z0-9 ]{1,16}$`) // validateUsername in validation.js
)

func oneOf(values ...string) func(string) (string, error) {
	return func(v string) (string, error) {
		for _, ok := range values {
			if v == ok {
				return v, nil
			}
		}
		return "", fmt.Errorf("must be one of %s", strings.Join(values, ", "))
	}
}

var proposableSettings = []proposableSetting{
	{ID: "theme", Label: "Theme", KeptIn: "browser", Allowed: "light, dark, system", clean: oneOf("light", "dark", "system")},
	{ID: "server_color", Label: "Server color", KeptIn: "browser", Allowed: "#rrggbb", clean: func(v string) (string, error) {
		if v = strings.ToLower(v); !settingsColorRE.MatchString(v) {
			return "", errors.New("must look like #7c3aed")
		}
		return v, nil
	}},
	{ID: "username", Label: "Your username", KeptIn: "browser", Allowed: "1 to 16 letters, numbers and spaces", clean: func(v string) (string, error) {
		if v = strings.TrimSpace(v); !settingsUsernameRE.MatchString(v) {
			return "", errors.New("must be 1 to 16 letters, numbers and spaces")
		}
		return v, nil
	}},
	{ID: "chatlog_screenshots", Label: "Screenshots in new sessions' chat logs", KeptIn: "browser", Allowed: "none, small, original", clean: oneOf("none", "small", "original")},
	{ID: machineNameSetting, Label: "This machine's name on the team portal", KeptIn: "server", Allowed: "up to 80 characters; only while on a team portal", clean: func(v string) (string, error) {
		name := cleanPortalName(v)
		if name == "" {
			return "", errPortalNoName
		}
		if name != strings.TrimSpace(v) {
			return "", errors.New("must be up to 80 characters, without line breaks")
		}
		if teamPortal.status().Role == portalOff {
			return "", errPortalIsOff
		}
		return name, nil
	}},
}

func findProposableSetting(id string) (proposableSetting, bool) {
	for _, s := range proposableSettings {
		if s.ID == id {
			return s, true
		}
	}
	return proposableSetting{}, false
}

// linkOnlySetting is one the user changes by hand; the Assistant may link to it.
type linkOnlySetting struct {
	Settings string `json:"settings"`
	URL      string `json:"url"`
	State    string `json:"state,omitempty"`
}

func linkOnlySettings() []linkOnlySetting {
	portal := teamPortal.status()
	team := "not on a team portal"
	if portal.Role != portalOff {
		team = fmt.Sprintf("%s, %d machine(s) connected", portal.Role, len(portal.Boxes))
	}
	tunnel := "not configured"
	if st := liveTunnelRuntime.snapshot(); st.Configured {
		tunnel = strings.TrimSpace(st.State + " " + st.URL)
	}
	return []linkOnlySetting{
		{Settings: "username and icon", URL: "/#settings/profile"},
		{Settings: "host, join or leave a team portal; its join link", URL: "/#settings/team", State: team},
		{Settings: "tunnel secrets", URL: "/#settings/tunnel", State: tunnel},
		{Settings: "environment variables for all new sessions", URL: "/#settings/env", State: fmt.Sprintf("%d set", serverEnvCount())},
		{Settings: "git logins, signing key, a repo's environment variables, sharing a session: in that session's own Settings (gear icon)"},
	}
}

type settingsChange struct {
	Setting string `json:"setting" jsonschema:"Setting id from list_settings"`
	Value   string `json:"value" jsonschema:"New value"`
}

type settingsProposal struct {
	id      string
	changes []settingsChange
	created time.Time
	applied bool
}

func (p *settingsProposal) state() string {
	if p.applied {
		return "applied"
	}
	return "waiting for the user"
}

type settingsProposalStore struct {
	mu   sync.Mutex
	list []*settingsProposal // oldest first
	now  func() time.Time
}

var settingsProposals = &settingsProposalStore{now: time.Now}

// dropOldLocked forgets what has expired.
func (st *settingsProposalStore) dropOldLocked() {
	for len(st.list) > 0 && st.now().Sub(st.list[0].created) >= settingsProposalTTL {
		st.list = st.list[1:]
	}
}

func (st *settingsProposalStore) add(changes []settingsChange) string {
	buf := make([]byte, 16)
	rand.Read(buf)
	p := &settingsProposal{id: hex.EncodeToString(buf), changes: changes}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.dropOldLocked()
	if len(st.list) >= settingsProposalMax {
		st.list = st.list[1:]
	}
	p.created = st.now()
	st.list = append(st.list, p)
	return p.id
}

func (st *settingsProposalStore) findLocked(id string) *settingsProposal {
	st.dropOldLocked()
	for _, p := range st.list {
		if p.id == id {
			return p
		}
	}
	return nil
}

var (
	errProposalGone    = errors.New("This change has expired. Ask the Assistant again.")
	errProposalApplied = errors.New("This change was applied already.")
)

// apply does the server's part and marks the proposal used. After an error it
// can be tried again. The browser's part follows, in the page.
func (st *settingsProposalStore) apply(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	p := st.findLocked(id)
	if p == nil {
		return errProposalGone
	}
	if p.applied {
		return errProposalApplied
	}
	for _, c := range p.changes {
		if c.Setting == machineNameSetting {
			if err := teamPortal.rename(c.Value); err != nil {
				return err
			}
		}
	}
	p.applied = true
	return nil
}

// --- the tools ---

// requireAssistant is what keeps the tools to the Assistant. Hiding them would
// not: a session can take the role after its agent has read the list of tools.
func requireAssistant(callerUUID string) error {
	if s := findAssistantSession(); s == nil || s.UUID != callerUUID {
		return errors.New("only the Assistant session can use this tool, and this session is not it")
	}
	return nil
}

func proposeSettingsTool(callerUUID string, changes []settingsChange) (map[string]string, error) {
	if err := requireAssistant(callerUUID); err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, errors.New("changes is empty")
	}
	seen := map[string]bool{}
	cleaned := make([]settingsChange, 0, len(changes))
	for _, c := range changes {
		s, ok := findProposableSetting(c.Setting)
		if !ok {
			return nil, fmt.Errorf("no setting %q can be proposed; see list_settings", c.Setting)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("%s is given twice", s.ID)
		}
		seen[s.ID] = true
		v, err := s.clean(c.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
		cleaned = append(cleaned, settingsChange{s.ID, v})
	}
	return map[string]string{
		"url":  "/#change/" + settingsProposals.add(cleaned),
		"note": "Nothing has changed yet. Reply to the user with this link; they click Apply there. Valid for 1 hour, once.",
	}, nil
}

type proposalSummary struct {
	URL     string           `json:"url"`
	Changes []settingsChange `json:"changes"`
	State   string           `json:"state"`
}

type settingsList struct {
	CanPropose []proposableSetting `json:"canPropose"`
	LinkOnly   []linkOnlySetting   `json:"linkOnly"`
	Proposals  []proposalSummary   `json:"proposals"`
}

func listSettingsTool(callerUUID string) (settingsList, error) {
	if err := requireAssistant(callerUUID); err != nil {
		return settingsList{}, err
	}
	out := settingsList{LinkOnly: linkOnlySettings(), Proposals: []proposalSummary{}}
	for _, s := range proposableSettings {
		if s.ID == machineNameSetting {
			s.Value = teamPortal.status().Name
		}
		out.CanPropose = append(out.CanPropose, s)
	}
	settingsProposals.mu.Lock()
	defer settingsProposals.mu.Unlock()
	settingsProposals.dropOldLocked()
	for _, p := range settingsProposals.list {
		out.Proposals = append(out.Proposals, proposalSummary{"/#change/" + p.id, p.changes, p.state()})
	}
	return out, nil
}

// --- the page ---

// handleSettingsProposalAPI serves the dialog, behind the normal login:
//
//	GET  /api/settings/proposal/{id}        -> {"changes": [{setting, label, value, current}], "applied"}
//	POST /api/settings/proposal/{id}/apply  -> 204, then the page does its part
func handleSettingsProposalAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, settingsProposalAPI), "/")
	switch {
	case action == "" && r.Method == http.MethodGet:
		serveSettingsProposal(w, id)
	case action == "apply" && r.Method == http.MethodPost:
		// A page on another site or port can post a form with the login
		// cookie, but not JSON without asking first.
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
			return
		}
		err := settingsProposals.apply(id)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, errProposalGone):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, errProposalApplied), errors.Is(err, errPortalIsOff):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			log.Printf("settings proposal: %v", err)
			http.Error(w, "could not save the change; see the server log", http.StatusInternalServerError)
		}
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func serveSettingsProposal(w http.ResponseWriter, id string) {
	type change struct {
		settingsChange
		Label   string `json:"label"`
		Current string `json:"current,omitempty"` // only for what the server keeps
	}
	settingsProposals.mu.Lock()
	p := settingsProposals.findLocked(id)
	var applied bool
	var changes []settingsChange
	if p != nil {
		applied, changes = p.applied, p.changes
	}
	settingsProposals.mu.Unlock()
	if p == nil {
		http.Error(w, errProposalGone.Error(), http.StatusNotFound)
		return
	}
	out := []change{}
	for _, c := range changes {
		s, _ := findProposableSetting(c.Setting)
		row := change{settingsChange: c, Label: s.Label}
		if c.Setting == machineNameSetting {
			row.Current = teamPortal.status().Name
		}
		out = append(out, row)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"changes": out, "applied": applied})
}
