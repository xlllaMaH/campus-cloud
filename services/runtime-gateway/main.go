// Runtime gateway: public proxy for student apps (:8080) and internal API (:8081).
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

type config struct {
	coreURL       string
	internalToken string
	baseDomain    string
	appsNetwork   string
	idleTimeout   time.Duration
	startTimeout  time.Duration
	maxActive     int
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func loadConfig() (config, error) {
	cfg := config{
		coreURL:       env("CORE_API_URL", "http://core-api:8000"),
		internalToken: os.Getenv("INTERNAL_TOKEN"),
		baseDomain:    env("BASE_DOMAIN", "localhost"),
		appsNetwork:   env("APPS_NETWORK", "paas-apps"),
	}
	// Without a token anyone who reaches port 8081 could call the internal API.
	if cfg.internalToken == "" {
		return cfg, errors.New("INTERNAL_TOKEN is not set")
	}

	var err error
	if cfg.idleTimeout, err = time.ParseDuration(env("IDLE_TIMEOUT", "60s")); err != nil || cfg.idleTimeout <= 0 {
		return cfg, errors.New("IDLE_TIMEOUT must be a positive duration like 60s")
	}
	if cfg.startTimeout, err = time.ParseDuration(env("START_TIMEOUT", "30s")); err != nil || cfg.startTimeout <= 0 {
		return cfg, errors.New("START_TIMEOUT must be a positive duration like 30s")
	}
	if cfg.maxActive, err = strconv.Atoi(env("MAX_ACTIVE", "5")); err != nil || cfg.maxActive <= 0 {
		return cfg, errors.New("MAX_ACTIVE must be a positive number")
	}
	return cfg, nil
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}

	docker, err := newDockerRuntime(cfg.appsNetwork)
	if err != nil {
		log.Fatal(err)
	}
	core := newCoreClient(cfg.coreURL, cfg.internalToken)
	apps := newManager(docker, cfg.startTimeout, cfg.idleTimeout, cfg.maxActive)

	// No read or write timeouts: proxied requests and WebSockets may live for a long time.
	public := &http.Server{Addr: ":8080", Handler: publicHandler(cfg.baseDomain, core, apps), ReadHeaderTimeout: 10 * time.Second}
	internal := &http.Server{Addr: ":8081", Handler: internalHandler(cfg.internalToken, core, apps), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Before the ports are open, so that no request creates a second container.
	if err := apps.Recover(ctx); err != nil {
		log.Fatalf("recover containers: %v", err)
	}
	go apps.Monitor(ctx)

	// Without the list of blocked addresses port 8081 is not opened at all.
	appSubnets, err := docker.Subnets(ctx)
	if err != nil {
		log.Fatalf("network %s: %v", cfg.appsNetwork, err)
	}
	internalListener, err := net.Listen("tcp", internal.Addr)
	if err != nil {
		log.Fatal(err)
	}
	serve := func(run func() error) {
		if err := run(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}
	go serve(public.ListenAndServe)
	go serve(func() error { return internal.Serve(filteredListener{internalListener, appSubnets}) })
	log.Print("runtime-gateway: public :8080, internal :8081")

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = public.Shutdown(shutdown)
	_ = internal.Shutdown(shutdown)
}
