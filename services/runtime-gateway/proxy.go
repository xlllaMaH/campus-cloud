package main

import (
	"errors"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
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

// startingPage is shown while the container starts. It reloads itself until the app is ready.
func startingPage(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprint(w, "<!doctype html>\n<meta charset=\"utf-8\">\n<meta http-equiv=\"refresh\" content=\"2\">\n"+
		"<title>Приложение запускается</title>\n<h1>Приложение запускается</h1>\n<p>Страница обновится сама.</p>\n")
}

// opensPage reports whether a person opens a page in a browser. Such a request can be answered
// with startingPage; a form, a script or an image has to wait for the app itself.
func opensPage(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

func publicHandler(baseDomain string, core *coreClient, apps *Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug, ok := slugFromHost(r.Host, baseDomain)
		if !ok {
			notFoundPage(w)
			return
		}

		info, err := core.runtime(slug)
		switch {
		case errors.Is(err, errProjectNotFound):
			// The gateway may have missed the DELETE call, for example while it was down.
			if apps.Known(slug) {
				if err := apps.Delete(r.Context(), slug); err != nil {
					log.Printf("%s: delete: %v", slug, err)
				}
			}
			notFoundPage(w)
		case errors.Is(err, errNoDeployment):
			errorPage(w, http.StatusConflict, "Ещё не задеплоено", "У проекта пока нет успешного деплоя. Запустите Deploy в панели.")
		case err != nil:
			// core-api is down: apps that already run keep working.
			if addr, release, ok := apps.AcquireRunning(slug); ok {
				defer release()
				proxyTo(apps, slug, addr).ServeHTTP(w, r)
				return
			}
			errorPage(w, http.StatusServiceUnavailable, "Сервис временно недоступен", "Попробуйте через несколько секунд.")
		default:
			serveApp(w, r, apps, info)
		}
	})
}

func serveApp(w http.ResponseWriter, r *http.Request, apps *Manager, info runtimeInfo) {
	// While the container starts, a browser gets a waiting page and other requests wait here.
	addr, release, err := apps.Acquire(r.Context(), info, !opensPage(r))
	switch {
	case r.Context().Err() != nil: // the browser is gone, nobody to answer
	case errors.Is(err, errProjectNotFound): // deleted while this request was waiting
		notFoundPage(w)
	case errors.Is(err, errStarting):
		startingPage(w)
	case errors.Is(err, errBusy):
		errorPage(w, http.StatusServiceUnavailable, "Слишком много запущенных приложений", "Подождите, пока одно из них уснёт, и обновите страницу.")
	case err != nil:
		errorPage(w, http.StatusServiceUnavailable, "Не удалось запустить приложение", "Причину смотрите в логах проекта в панели. Приложение должно слушать 0.0.0.0 и порт из настроек проекта.")
	default:
		defer release()
		proxyTo(apps, info.Slug, addr).ServeHTTP(w, r)
	}
}

// proxyTo forwards a request to a container. WebSockets work too: ServeHTTP returns when they close.
func proxyTo(apps *Manager, slug, addr string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: addr})
			pr.Out.Host = pr.In.Host // the app sees the public address
			pr.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			log.Printf("proxy %s: %v", addr, err)
			apps.Check(slug) // if the container has died, the next request starts it again
			errorPage(w, http.StatusBadGateway, "Приложение не отвечает", "Обновите страницу через несколько секунд.")
		},
	}
}
