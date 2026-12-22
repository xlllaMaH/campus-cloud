package main

import (
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"regexp"
	"strings"
)

// Same rule as in the contract.
var slugRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// slugFromHost turns "hello.localhost:8080" into "hello".
func slugFromHost(host, baseDomain string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	slug, ok := strings.CutSuffix(strings.ToLower(host), "."+strings.ToLower(baseDomain))
	if !ok || !slugRe.MatchString(slug) {
		return "", false
	}
	return slug, true
}

// errorPage sends a small human readable page.
func errorPage(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<!doctype html>\n<meta charset=\"utf-8\">\n<title>%[1]s</title>\n<h1>%[1]s</h1>\n<p>%[2]s</p>\n",
		html.EscapeString(title), html.EscapeString(text))
}

func notFoundPage(w http.ResponseWriter) {
	errorPage(w, http.StatusNotFound, "Приложение не найдено", "Проверьте адрес.")
}

func publicHandler(baseDomain string, core *coreClient) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug, ok := slugFromHost(r.Host, baseDomain)
		if !ok {
			notFoundPage(w)
			return
		}

		info, err := core.runtime(slug)
		switch {
		case errors.Is(err, errProjectNotFound):
			notFoundPage(w)
		case errors.Is(err, errNoDeployment):
			errorPage(w, http.StatusConflict, "Ещё не задеплоено", "У проекта пока нет успешного деплоя. Запустите Deploy в панели.")
		case err != nil:
			errorPage(w, http.StatusServiceUnavailable, "Сервис временно недоступен", "Попробуйте через несколько секунд.")
		default:
			fmt.Fprintln(w, info.DeploymentID)
		}
	})
}
