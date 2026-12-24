package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed login.html
var loginPage string

const (
	cookieName  = "nextport"
	sessionLife = 30 * 24 * time.Hour
	maxFailures = 10 // per minute, across everyone
)

// auth keeps no session list: the cookie is an expiry time signed with a key made
// from the password, so restarts keep people signed in and a new password signs them out.
type auth struct {
	password, token string
	key             []byte

	mu       sync.Mutex
	failures int
	window   time.Time
}

func newAuth(password, token string) (*auth, error) {
	// Slow on purpose, so a stolen cookie is no shortcut to guessing the password. Runs once.
	key, err := pbkdf2.Key(sha256.New, password, []byte("nextport session v1"), 600_000, 32)
	return &auth{password: password, token: token, key: key}, err
}

func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

func (a *auth) sign(exp string) string {
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(exp))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *auth) signedIn(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	exp, mac, _ := strings.Cut(c.Value, ".")
	if !hmac.Equal([]byte(mac), []byte(a.sign(exp))) {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && time.Now().Unix() < n
}

func (a *auth) setCookie(w http.ResponseWriter, r *http.Request, life time.Duration) {
	c := &http.Cookie{Name: cookieName, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: -1}
	if life > 0 {
		exp := strconv.FormatInt(time.Now().Add(life).Unix(), 10)
		c.Value, c.MaxAge = exp+"."+a.sign(exp), int(life.Seconds())
	}
	http.SetCookie(w, c)
}

// try checks a password unless there were too many wrong ones in the last minute. The limit
// is shared because behind a tunnel every visitor arrives from the same address.
func (a *auth) try(password string) (ok, limited bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.window) > time.Minute {
		a.failures, a.window = 0, time.Now()
	}
	if a.failures >= maxFailures {
		return false, true
	}
	if same(password, a.password) {
		return true, false
	}
	a.failures++
	return false, false
}

func (a *auth) showLogin(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if msg != "" {
		msg = `<p role="alert">` + msg + `</p>`
	}
	w.Write([]byte(strings.Replace(loginPage, "<!--message-->", msg, 1)))
}

func (a *auth) login(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		if a.signedIn(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		a.showLogin(w, 200, "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	ok, limited := a.try(r.PostFormValue("password"))
	switch {
	case limited:
		a.showLogin(w, 429, "Too many wrong passwords. Wait a minute, then try again.")
	case !ok:
		a.showLogin(w, 401, "That password isn't right.")
	default:
		a.setCookie(w, r, sessionLife)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func (a *auth) logout(w http.ResponseWriter, r *http.Request) {
	a.setCookie(w, r, 0)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// page guards the dashboard and keeps regular visitors signed in.
func (a *auth) page(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.signedIn(r) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		a.setCookie(w, r, sessionLife)
		h(w, r)
	}
}

// api accepts the session cookie or, if TOKEN is set, that token.
func (a *auth) api(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !a.signedIn(r) && !(a.token != "" && bearer && same(t, a.token)) {
			http.Error(w, "Sign in, or send Authorization: Bearer <TOKEN>.", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}
