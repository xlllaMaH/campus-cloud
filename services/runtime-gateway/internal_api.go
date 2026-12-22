package main

import (
	"crypto/subtle"
	"net/http"
)

// internalHandler serves port 8081. The token is checked before routing, so every route is protected.
func internalHandler(token string) http.Handler {
	mux := http.NewServeMux()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Internal-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
