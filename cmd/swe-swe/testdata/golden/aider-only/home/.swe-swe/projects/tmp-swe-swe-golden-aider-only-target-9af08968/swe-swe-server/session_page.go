package main

import (
	"log"
	"net/http"
	"os"
)

// sessionPageData is what page-templates/index.html is rendered from. A
// joined session's comes from its owner's box (portal_joined.go).
type sessionPageData struct {
	UUID              string `json:"uuid"`
	UUIDShort         string `json:"-"`
	Assistant         string `json:"assistant"`
	AssistantName     string `json:"assistant_name"`
	Version           string `json:"-"`
	LocalUserName     string `json:"local_user_name"`
	LocalUserEmail    string `json:"local_user_email"`
	WhereKey          string `json:"where_key"`
	InitSHA           string `json:"init_sha"`
	LocalGPGOverrides string `json:"local_gpg_overrides"`
	LocalRemoteHost   string `json:"local_remote_host"`
	SessionMode       string `json:"session_mode"`
	// TeamBox names the machine a joined session runs on, "" = this one.
	TeamBox string `json:"-"`
	// LinkGuest: they came by a share link and cannot open the homepage.
	LinkGuest bool `json:"-"`
}

// newSessionPageData reads the page's details from workDir. live = the session
// exists, so workDir is its own and its git identity is worth showing.
func newSessionPageData(uuid, assistant, assistantName, mode, workDir string, live bool) sessionPageData {
	d := sessionPageData{UUID: uuid, Assistant: assistant, AssistantName: assistantName, SessionMode: mode}
	if live {
		d.LocalUserName, d.LocalUserEmail = readLocalGitUser(workDir)
	}
	// Empty WorkDir means server cwd (see Session.WorkDir comment).
	// Resolve so it matches the dialog's canonical whereKey (data.path).
	if workDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			workDir = cwd
		}
	}
	d.WhereKey = workDir
	// Init-commit SHA gives the browser a repo-identity it can bind
	// stored signing keys to (auto-restore only fires when the
	// browser's (origin, init_sha) trust entry matches the current
	// session). Empty for non-git workdirs or empty repos.
	d.InitSHA = repoInitSHA(workDir)
	// Local-repo signing overrides: any key set in <workdir>/.git/config
	// will silently win over the per-session GIT_CONFIG_GLOBAL we
	// write. Surfaced in the SSH Signing tab so users can fix the
	// trap (typically a host-leftover `gpg.format = openpgp`) before
	// they hit "gpg failed to sign" on commit.
	d.LocalGPGOverrides = readLocalSigningOverrides(workDir)
	// Host of the workdir's origin remote, used to autofill the
	// Git HTTPS Host field so a non-github forge's stored creds
	// apply without the user switching Host first.
	d.LocalRemoteHost = readLocalRemoteHost(workDir)
	return d
}

func renderSessionPage(w http.ResponseWriter, d sessionPageData) {
	d.Version = Version + "-" + GitCommit
	d.UUIDShort = d.UUID
	if len(d.UUID) >= 5 {
		d.UUIDShort = d.UUID[:5]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The Terminal pane shows a session page inside a frame.
	stampSameOriginFraming(w.Header())
	if err := indexTemplate.Execute(w, d); err != nil {
		log.Printf("Template error: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}
