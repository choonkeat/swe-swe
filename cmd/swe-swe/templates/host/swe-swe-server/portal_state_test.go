package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortalStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal", "state.json")
	if st, err := loadPortalState(path); err != nil || st.Role != portalOff {
		t.Fatalf("no file: %+v, %v", st, err)
	}
	want := portalState{Role: portalHost, Address: "https://team.example.com", Key: newPortalKey(), BoxID: "b1", Name: "Ann"}
	if err := savePortalState(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err := loadPortalState(path); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Errorf("mode = %v, %v; the file holds the team key", fi.Mode().Perm(), err)
	}
}

func TestPortalStateUnusableFileIsOffAndKept(t *testing.T) {
	for name, content := range map[string]string{
		"not json":     `{"role":"ho`,
		"unknown role": `{"role":"boss"}`,
		"no key":       `{"role":"host","address":"https://a.example","box_id":"b"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			os.WriteFile(path, []byte(content), 0600)
			p := openPortal(path, fastPortalOptions())
			if p.state.Role != portalOff {
				t.Errorf("role = %q", p.state.Role)
			}
			if got, _ := os.ReadFile(path); string(got) != content {
				t.Errorf("file was changed to %q", got)
			}
			// A deliberate new choice works, and still keeps the old content.
			if err := p.host("https://a.example", ""); err != nil {
				t.Fatal(err)
			}
			kept, _ := filepath.Glob(path + ".unreadable-*")
			if len(kept) != 1 {
				t.Fatalf("kept copies: %v", kept)
			}
			if got, _ := os.ReadFile(kept[0]); string(got) != content {
				t.Errorf("kept copy = %q", got)
			}
		})
	}
}

func TestParsePortalAddress(t *testing.T) {
	for in, want := range map[string]string{
		"team.example.com":                    "https://team.example.com",
		" https://Team.Example.com/ ":         "https://team.example.com",
		"https://team.example.com:1977/a?b#c": "https://team.example.com:1977",
		"http://localhost:1977":               "http://localhost:1977",
		"":                                    "",
		"ftp://team.example.com":              "",
		"https://":                            "",
		"https://user:pw@team.example.com":    "",
	} {
		got, err := parsePortalAddress(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("parsePortalAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestPortalJoinLink(t *testing.T) {
	key := newPortalKey()
	link := portalJoinLink("https://team.example.com:8443", key)
	if link != "https://team.example.com:8443/swe-swe-portal/connect#"+key {
		t.Errorf("link = %q", link)
	}
	address, gotKey, err := parsePortalJoinLink(" " + link + "\n")
	if err != nil || address != "https://team.example.com:8443" || gotKey != key {
		t.Errorf("parsed %q, %q, %v", address, gotKey, err)
	}
	for _, bad := range []string{
		"", "hello", "https://team.example.com",
		"https://team.example.com/swe-swe-portal/connect",
		"https://team.example.com/swe-swe-portal/connect#short",
		"https://team.example.com/other#" + key,
		"/swe-swe-portal/connect#" + key,
	} {
		_, _, err := parsePortalJoinLink(bad)
		if err == nil {
			t.Errorf("accepted %q", bad)
		} else if strings.Contains(err.Error(), key) {
			t.Errorf("error repeats the team key: %v", err)
		}
	}
}

func TestPortalNameNobodyChose(t *testing.T) {
	for host, want := range map[string]string{"71794ca14eaa": "swe-swe 7179", "anns-mbp": "anns-mbp", "": "swe-swe"} {
		if got := fallbackPortalName(host); got != want {
			t.Errorf("fallbackPortalName(%q) = %q, want %q", host, got, want)
		}
	}
	// Saved by an earlier version, which used the container's id.
	path := filepath.Join(t.TempDir(), "portal", "state.json")
	for saved, want := range map[string]string{"71794ca14eaa": "", "Ann": "Ann"} {
		if err := savePortalState(path, portalState{Role: portalOff, Name: saved}); err != nil {
			t.Fatal(err)
		}
		if st, err := loadPortalState(path); err != nil || st.Name != want {
			t.Errorf("saved %q, loaded %q, %v; want %q", saved, st.Name, err, want)
		}
	}
}
