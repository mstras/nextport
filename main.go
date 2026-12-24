// nextport shows which host ports are in use, by what, and which one to use next.
// It scans only when asked: no polling, no database, no dependencies.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var page []byte

type span struct{ lo, hi int }

type server struct {
	scan     *scanner
	rng      span
	reserved []span
	linkHost string

	mu   sync.Mutex
	last *result
	at   time.Time
}

// ports returns a scan at most two seconds old, so several quick requests share one.
func (s *server) ports(fresh bool) *result {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil || fresh || time.Since(s.at) > 2*time.Second {
		s.last = s.scan.run()
		s.at = time.Now()
		debug.FreeOSMemory() // hand the scan's memory back instead of sitting on it
	}
	return s.last
}

// next finds the lowest run of count free ports at or after from, wrapping to the range start.
func (s *server) next(r *result, from, count int) (int, bool) {
	busy := map[int]bool{}
	for _, p := range r.Ports {
		busy[p.Port] = true
	}
	for _, x := range s.reserved {
		for p := x.lo; p <= x.hi; p++ {
			busy[p] = true
		}
	}
	find := func(lo int) (int, bool) {
		run := 0
		for p := lo; p <= s.rng.hi; p++ {
			if busy[p] || browserBlocked[p] {
				run = 0
				continue
			}
			if run++; run == count {
				return p - count + 1, true
			}
		}
		return 0, false
	}
	if from > s.rng.lo {
		if p, ok := find(from); ok {
			return p, true
		}
	}
	return find(s.rng.lo)
}

// Ports above 1023 that Chrome and Firefox refuse to open.
var browserBlocked = map[int]bool{1719: true, 1720: true, 1723: true, 2049: true, 3659: true, 4045: true,
	4190: true, 5060: true, 5061: true, 6000: true, 6566: true, 6665: true, 6666: true, 6667: true,
	6668: true, 6669: true, 6679: true, 6697: true, 10080: true}

func query(r *http.Request, key string, def, max int) (int, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		return 0, fmt.Errorf("%s must be a number from 1 to %d", key, max)
	}
	return n, nil
}

func (s *server) handleNext(w http.ResponseWriter, r *http.Request) {
	from, err := query(r, "from", s.rng.lo, 65535)
	count, err2 := query(r, "count", 1, 100)
	if err == nil {
		err = err2
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	res := s.ports(false)
	if res.Partial {
		http.Error(w, "Not suggesting a port because the scan is incomplete: "+strings.Join(res.Warnings, " "), 503)
		return
	}
	p, ok := s.next(res, from, count)
	if !ok {
		http.Error(w, fmt.Sprintf("No free run of %d in %d-%d. Widen RANGE.", count, s.rng.lo, s.rng.hi), 404)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, p)
}

func (s *server) handlePorts(w http.ResponseWriter, r *http.Request) {
	res := s.ports(r.URL.Query().Has("fresh"))
	held := []int{}
	for _, x := range s.reserved {
		for p := x.lo; p <= x.hi; p++ {
			held = append(held, p)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		*result
		From     int    `json:"from"`
		To       int    `json:"to"`
		Reserved []int  `json:"reserved"`
		LinkHost string `json:"linkHost"`
	}{res, s.rng.lo, s.rng.hi, held, s.linkHost})
}

func parseSpan(v string) (span, error) {
	a, b, two := strings.Cut(strings.TrimSpace(v), "-")
	if !two {
		b = a
	}
	lo, e1 := strconv.Atoi(strings.TrimSpace(a))
	hi, e2 := strconv.Atoi(strings.TrimSpace(b))
	if e1 != nil || e2 != nil || lo < 1 || hi > 65535 || lo > hi {
		return span{}, fmt.Errorf("%q is not a port or a range like 8000-9999", v)
	}
	return span{lo, hi}, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x := w.Header()
		x.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self'; manifest-src 'self'; worker-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		x.Set("X-Content-Type-Options", "nosniff")
		x.Set("Referrer-Policy", "same-origin")
		x.Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func main() {
	log.SetFlags(0)
	password, token := os.Getenv("PASSWORD"), os.Getenv("TOKEN")
	if len(password) < 12 {
		log.Fatal("PASSWORD: set one with at least 12 characters")
	}
	if token != "" && len(token) < 24 {
		log.Fatal("TOKEN: use at least 24 characters, or leave it empty")
	}
	a, err := newAuth(password, token)
	if err != nil {
		log.Fatal(err)
	}
	s := &server{linkHost: os.Getenv("LINK_HOST"), scan: newScanner(env("DOCKER_HOST", "unix:///var/run/docker.sock"))}
	if s.rng, err = parseSpan(env("RANGE", "8000-9999")); err != nil {
		log.Fatal("RANGE: ", err)
	}
	for _, v := range strings.Split(os.Getenv("RESERVED"), ",") {
		if strings.TrimSpace(v) == "" {
			continue
		}
		x, err := parseSpan(v)
		if err != nil {
			log.Fatal("RESERVED: ", err)
		}
		s.reserved = append(s.reserved, x)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.page(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	}))
	mux.HandleFunc("GET /login", a.login)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)
	addPWA(mux, env("ICON", "nextport"))
	mux.HandleFunc("GET /api/ports", a.api(s.handlePorts))
	mux.HandleFunc("GET /next", a.api(s.handleNext))

	l, err := net.Listen("tcp", ":"+env("PORT", "7070"))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("nextport listening on %s, suggesting from %d-%d", l.Addr(), s.rng.lo, s.rng.hi)
	srv := &http.Server{Handler: secure(http.NewCrossOriginProtection().Handler(mux)), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	log.Fatal(srv.Serve(l))
}
