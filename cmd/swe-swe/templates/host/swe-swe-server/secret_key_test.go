package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func askSecretKey(t *testing.T, contentType, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, secretKeyAPI, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	handleSecretKeyAPI(w, r)
	var got struct{ Key string }
	json.Unmarshal(w.Body.Bytes(), &got)
	return w.Code, got.Key
}

func setServerPassword(t *testing.T, password string) {
	t.Helper()
	old := takenPassword
	takenPassword = ""
	t.Setenv(passwordEnvKey, password)
	t.Cleanup(func() { takenPassword = old })
}

func TestSecretKey(t *testing.T) {
	const js = "application/json"
	saltA := `{"salt":"` + strings.Repeat("a", 32) + `"}`
	saltB := `{"salt":"` + strings.Repeat("b", 32) + `"}`

	setServerPassword(t, "one")
	code, a := askSecretKey(t, js, saltA)
	if raw, err := base64.StdEncoding.DecodeString(a); code != 200 || err != nil || len(raw) != 32 {
		t.Fatalf("code %d, key of %d bytes, %v", code, len(raw), err)
	}
	if _, again := askSecretKey(t, js, saltA); again != a {
		t.Error("same password and salt gave another key")
	}
	if _, b := askSecretKey(t, js, saltB); b == a {
		t.Error("another salt gave the same key")
	}

	setServerPassword(t, "two")
	if _, changed := askSecretKey(t, js, saltA); changed == a {
		t.Error("another password gave the same key")
	}
	earlier := strings.TrimSuffix(saltA, "}") + `,"password":"one"}`
	if _, got := askSecretKey(t, js, earlier); got != a {
		t.Error("the earlier password did not give the earlier key")
	}

	setServerPassword(t, "")
	if code, got := askSecretKey(t, js, saltA); code != 200 || got != "" {
		t.Errorf("without a login: code %d, key %q", code, got)
	}
	if _, got := askSecretKey(t, js, earlier); got != a {
		t.Error("without a login, the earlier password did not give the earlier key")
	}
}

// The key must be the same after an update, or saved secrets become unreadable.
func TestSecretKeyNeverChanges(t *testing.T) {
	setServerPassword(t, "one")
	_, got := askSecretKey(t, "application/json", `{"salt":"`+strings.Repeat("a", 32)+`"}`)
	if want := "z6RCZxX+vKFH8kN4NKidWfPA8lEC1w7ZelQjwZtZGVc="; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestSecretKeyRefuses(t *testing.T) {
	setServerPassword(t, "one")
	good := `{"salt":"` + strings.Repeat("a", 32) + `"}`
	for _, c := range []struct {
		contentType, body string
		want              int
	}{
		{"text/plain", good, http.StatusUnsupportedMediaType},
		{"application/json", `{"salt":"short"}`, http.StatusBadRequest},
		{"application/json", `{}`, http.StatusBadRequest},
		{"application/json", `no`, http.StatusBadRequest},
	} {
		if code, key := askSecretKey(t, c.contentType, c.body); code != c.want || key != "" {
			t.Errorf("%s %s: code %d, key %q", c.contentType, c.body, code, key)
		}
	}
	w := httptest.NewRecorder()
	handleSecretKeyAPI(w, httptest.NewRequest(http.MethodGet, secretKeyAPI, nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
}
