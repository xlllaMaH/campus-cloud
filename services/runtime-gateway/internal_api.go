package main

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
)

const (
	defaultTail = 200
	maxTail     = 5000
)

// parseTail reads the number of log lines from the query. A huge number becomes maxTail.
func parseTail(value string) (int, bool) {
	if value == "" {
		return defaultTail, true
	}
	n, err := strconv.Atoi(value) // out of range still returns the closest int
	if (err != nil && !errors.Is(err, strconv.ErrRange)) || n < 1 {
		return 0, false
	}
	return min(n, maxTail), true
}

// filteredListener drops connections of the blocked networks before any byte is read.
// Student apps share a network with the gateway, and port 8081 is not for them.
type filteredListener struct {
	net.Listener
	blocked []netip.Prefix
}

func (l filteredListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil || !l.isBlocked(conn.RemoteAddr()) && !l.isBlocked(conn.LocalAddr()) {
			return conn, err
		}
		_ = conn.Close()
	}
}

func (l filteredListener) isBlocked(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return true
	}
	ip := tcp.AddrPort().Addr().Unmap() // IPv4 comes as ::ffff:a.b.c.d on a dual stack socket
	return slices.ContainsFunc(l.blocked, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// internalHandler serves port 8081. The token is checked before routing, so every route is protected.
func internalHandler(token string, core *coreClient, apps *Manager) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /internal/projects/{slug}/logs", func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		if !slugRe.MatchString(slug) {
			http.NotFound(w, r)
			return
		}
		tail, ok := parseTail(r.URL.Query().Get("tail"))
		if !ok {
			http.Error(w, "tail must be a positive number", http.StatusBadRequest)
			return
		}
		// Collected first, so that an error can still change the status code.
		var logs bytes.Buffer
		if err := apps.Logs(r.Context(), slug, tail, &logs); err != nil {
			log.Printf("%s: logs: %v", slug, err)
			http.Error(w, "docker error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(logs.Bytes())
	})

	mux.HandleFunc("DELETE /internal/projects/{slug}", func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		if !slugRe.MatchString(slug) {
			http.NotFound(w, r)
			return
		}
		core.forget(slug)
		if err := apps.Delete(r.Context(), slug); err != nil {
			log.Printf("%s: delete: %v", slug, err)
			http.Error(w, "docker error", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Internal-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
