package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"sync"
	"time"
)

const (
	passwordRounds = 600000
	maxPassword    = 256
	sessionAge     = 12 * time.Hour
	sessionCookie  = "localgit_session"
	csrfCookie     = "localgit_csrf"
)

type passwordRecord struct {
	Admin    bool   `json:"admin,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Salt     []byte `json:"salt"`
	Hash     []byte `json:"hash"`
}

func newPasswordRecord(password string) (passwordRecord, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return passwordRecord{}, err
	}
	hash := passwordHash([]byte(password), salt, passwordRounds)
	return passwordRecord{Salt: salt, Hash: hash[:]}, nil
}

// PBKDF2-HMAC-SHA256 with one output block (32 bytes).
func passwordHash(password, salt []byte, rounds int) [sha256.Size]byte {
	mac := hmac.New(sha256.New, password)
	mac.Write(salt)
	mac.Write([]byte{0, 0, 0, 1})
	var previous, result [sha256.Size]byte
	mac.Sum(previous[:0])
	result = previous

	for i := 1; i < rounds; i++ {
		mac.Reset()
		mac.Write(previous[:])
		mac.Sum(previous[:0])
		for j := range result {
			result[j] ^= previous[j]
		}
	}
	return result
}

func (a *app) authenticate(name, password string) (bool, error) {
	if len(password) < 12 || len(password) > maxPassword {
		return false, nil
	}
	record, err := a.store.readAccount(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	found := err == nil && !record.Disabled && len(record.Salt) == 16 && len(record.Hash) == sha256.Size
	if !found {
		record = passwordRecord{Salt: make([]byte, 16), Hash: make([]byte, sha256.Size)}
	}
	return record.matches(password) && found, nil
}

func (record passwordRecord) matches(value string) bool {
	hash := passwordHash([]byte(value), record.Salt, passwordRounds)
	return subtle.ConstantTimeCompare(hash[:], record.Hash) == 1
}

type session struct {
	username string
	expires  time.Time
}

type sessionStore struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]session
}

func token() (string, error) {
	var buffer [32]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer[:]), nil
}

func cookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge,
	})
}

func (s *sessionStore) user(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	key := sha256.Sum256([]byte(c.Value))
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[key]
	if time.Now().Before(entry.expires) {
		return entry.username
	}
	delete(s.entries, key)
	return ""
}

func (s *sessionStore) invalidate(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, entry := range s.entries {
		if entry.username == user {
			delete(s.entries, key)
		}
	}
}

func (s *sessionStore) forget(r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err == nil {
		s.mu.Lock()
		delete(s.entries, sha256.Sum256([]byte(c.Value)))
		s.mu.Unlock()
	}
}

func (s *sessionStore) start(w http.ResponseWriter, r *http.Request, name string) error {
	value, err := token()
	if err != nil {
		return err
	}
	s.forget(r)
	now := time.Now()
	s.mu.Lock()
	for key, entry := range s.entries {
		if !now.Before(entry.expires) {
			delete(s.entries, key)
		}
	}
	s.entries[sha256.Sum256([]byte(value))] = session{username: name, expires: now.Add(sessionAge)}
	s.mu.Unlock()
	cookie(w, sessionCookie, value, int(sessionAge.Seconds()))
	return nil
}

func csrfToken(w http.ResponseWriter, r *http.Request) (string, error) {
	c, err := r.Cookie(csrfCookie)
	if err == nil && len(c.Value) == base64.RawURLEncoding.EncodedLen(32) {
		return c.Value, nil
	}
	value, err := token()
	if err == nil {
		cookie(w, csrfCookie, value, 0)
	}
	return value, err
}

func validCSRF(r *http.Request) bool {
	c, err := r.Cookie(csrfCookie)
	return err == nil && len(c.Value) == base64.RawURLEncoding.EncodedLen(32) &&
		subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostForm.Get("csrf"))) == 1
}
