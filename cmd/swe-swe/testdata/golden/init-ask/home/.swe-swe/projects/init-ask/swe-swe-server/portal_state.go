package main

// portal_state.go -- what this box remembers about the team portal.
//
// Any swe-swe can host the portal; the others join it. One small file,
// {sweHomeDir}/portal/state.json, holds the role, the host's address and the
// team key. No file means no portal, and nothing else in the server changes.
//
// The team key and the box secret are live credentials: never log them.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type portalRole string

const (
	portalOff    portalRole = "off"
	portalHost   portalRole = "host"
	portalMember portalRole = "member"
)

// portalConnectPath is the one path a host accepts links on. It is exempt from
// the login cookie (authMiddleware, and a Traefik router in docker-compose.yml)
// and checks the team key instead.
const portalConnectPath = "/swe-swe-portal/connect"

type portalState struct {
	Role portalRole `json:"role"`
	// Address is the host's origin, e.g. "https://team.example.com".
	Address string `json:"address,omitempty"`
	// Key is the team key in use: our own when hosting, the host's when joined.
	Key string `json:"key,omitempty"`
	// HostKey is our own team key, kept while not hosting so the join link
	// stays the same until someone regenerates it.
	HostKey string `json:"host_key,omitempty"`
	// BoxID identifies this box to the portal. It is the same each time this box
	// joins the same portal with the same link: portal_identity.go.
	BoxID string `json:"box_id,omitempty"`
	// BoxSecret proves that BoxID is ours. Created on the first join, then kept.
	BoxSecret string `json:"box_secret,omitempty"`
	// Name is empty until a person picks one: see nameOrDefault.
	Name string `json:"name,omitempty"`
}

// nameOrDefault is the name other boxes see when nobody types one.
// The browser suggests one from the login name (portal.js), which this side never
// learns, so this is for when there is none.
func (st portalState) nameOrDefault() string {
	if st.Name != "" {
		return st.Name
	}
	if u := localUnique(); u != "" {
		return u
	}
	host, _ := os.Hostname()
	return fallbackPortalName(host)
}

// containerIDRE matches the hostname Docker makes up: it names nothing.
var containerIDRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

func fallbackPortalName(hostname string) string {
	if hostname == "" {
		return "swe-swe"
	}
	if containerIDRE.MatchString(hostname) {
		return "swe-swe " + hostname[:4] // still tells two of them apart
	}
	return hostname
}

func portalStatePath() string {
	return filepath.Join(sweHomeDir, "portal", "state.json")
}

// loadPortalState reads the state file. A missing file is "off" with no error.
// An unusable one is also "off", with the error, and stays on disk untouched.
func loadPortalState(path string) (portalState, error) {
	off := portalState{Role: portalOff}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return off, nil
	}
	if err != nil {
		return off, err
	}
	var st portalState
	if err := json.Unmarshal(data, &st); err != nil {
		return off, fmt.Errorf("%s: %w", path, err)
	}
	if containerIDRE.MatchString(st.Name) {
		st.Name = "" // earlier versions saved the container's id; nobody chose it
	}
	switch st.Role {
	case portalOff:
		return st, nil
	case portalHost, portalMember:
		if _, err := parsePortalAddress(st.Address); err != nil {
			return off, fmt.Errorf("%s: %w", path, err)
		}
		if !portalKeyRE.MatchString(st.Key) || st.BoxID == "" {
			return off, fmt.Errorf("%s: missing team key or box id", path)
		}
		return st, nil
	}
	return off, fmt.Errorf("%s: unknown role %q", path, st.Role)
}

// savePortalState writes the file readable by this user only. A file that
// loadPortalState could not use is moved aside first, never overwritten.
func savePortalState(path string, st portalState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if _, err := loadPortalState(path); err != nil {
		aside := fmt.Sprintf("%s.unreadable-%d", path, time.Now().UnixNano())
		if err := os.Rename(path, aside); err != nil {
			return err
		}
	}
	return atomicWriteFile(path, append(data, '\n'), 0600)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func newPortalKey() string { return randomHex(32) }

var portalKeyRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// parsePortalAddress reduces what a person typed, or what the browser's address
// bar shows, to an origin. No scheme means https.
func parsePortalAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("address is empty")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("address is not valid")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("address must start with https:// or http://")
	}
	if u.User != nil {
		return "", errors.New("address must not contain a username or password")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// portalHostname is what "Shared on {hostname}" shows.
func portalHostname(address string) string {
	if u, err := url.Parse(address); err == nil {
		return u.Host
	}
	return ""
}

// portalJoinLink puts the key after the "#": browsers and proxies never send
// or log that part.
func portalJoinLink(address, key string) string {
	return address + portalConnectPath + "#" + key
}

func parsePortalJoinLink(link string) (address, key string, err error) {
	bad := errors.New("this is not a team portal link; copy the whole link from the hosting machine")
	u, perr := url.Parse(strings.TrimSpace(link))
	if perr != nil || u.Path != portalConnectPath || !portalKeyRE.MatchString(u.Fragment) {
		return "", "", bad // never echo the link: it may contain the key
	}
	if address, err = parsePortalAddress(u.Scheme + "://" + u.Host); err != nil {
		return "", "", bad
	}
	return address, u.Fragment, nil
}
