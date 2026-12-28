package main

// The key a browser encrypts its saved secrets with (static/modules/secret-store.js,
// docs/adr/0048). It comes from the login password and a random value that the
// browser keeps, so nothing is stored here and a rebuilt server gives the same
// key. Without a login there is none.

import (
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/crypto/scrypt"
)

const secretKeyAPI = "/api/secret-key"

var secretKeySaltRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// secretKeys remembers what was worked out for the current password: every page
// load asks, and scrypt is slow and takes 32 MB on purpose. The lock also keeps
// it to one at a time.
var secretKeys = struct {
	sync.Mutex
	password string
	bySalt   map[string][]byte
}{}

const secretKeysMax = 100

func deriveSecretKey(password, salt string) ([]byte, error) {
	return scrypt.Key([]byte(password), []byte("swe-swe saved secrets 1 "+salt), 1<<15, 8, 1, 32)
}

func secretKey(salt, earlierPassword string) ([]byte, error) {
	secretKeys.Lock()
	defer secretKeys.Unlock()
	if earlierPassword != "" {
		return deriveSecretKey(earlierPassword, salt)
	}
	password := serverPassword()
	if secretKeys.password != password || len(secretKeys.bySalt) >= secretKeysMax {
		secretKeys.password, secretKeys.bySalt = password, nil
	}
	if key := secretKeys.bySalt[salt]; key != nil {
		return key, nil
	}
	key, err := deriveSecretKey(password, salt)
	if err != nil {
		return nil, err
	}
	if secretKeys.bySalt == nil {
		secretKeys.bySalt = map[string][]byte{}
	}
	secretKeys.bySalt[salt] = key
	return key, nil
}

// handleSecretKeyAPI answers behind the normal login:
//
//	POST {"salt": "<32 hex>"}                    -> {"key": "<base64>"}, or {"key": ""} without a login password
//	POST {"salt": ..., "password": "<earlier>"}  -> the key that went with that password
func handleSecretKeyAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// A page on another port can post a form with the login cookie, but not
	// JSON without asking first.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Salt     string `json:"salt"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || !secretKeySaltRE.MatchString(req.Salt) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var key []byte
	if req.Password != "" || serverPassword() != "" {
		var err error
		if key, err = secretKey(req.Salt, req.Password); err != nil {
			log.Printf("secret key: %v", err)
			http.Error(w, "could not make the key", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"key": base64.StdEncoding.EncodeToString(key)})
}
