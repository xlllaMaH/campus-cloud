// Command build-service takes build jobs from RabbitMQ, builds Docker images
// and reports the result to core-api.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type config struct {
	rabbitURL    string
	coreURL      string
	token        string
	registry     string
	buildTimeout time.Duration
}

func loadConfig() (config, error) {
	var missing []string
	get := func(name string) string {
		value := os.Getenv(name)
		if value == "" {
			missing = append(missing, name)
		}
		return value
	}

	cfg := config{
		rabbitURL: get("RABBITMQ_URL"),
		coreURL:   strings.TrimRight(get("CORE_API_URL"), "/"),
		token:     get("INTERNAL_TOKEN"),
		registry:  get("REGISTRY"),
	}
	timeout := get("BUILD_TIMEOUT")
	if len(missing) > 0 {
		return cfg, errors.New("missing environment variables: " + strings.Join(missing, ", "))
	}

	var err error
	cfg.buildTimeout, err = time.ParseDuration(timeout)
	if err != nil || cfg.buildTimeout <= 0 {
		return cfg, fmt.Errorf("BUILD_TIMEOUT must be a positive duration like 10m, got %q", timeout)
	}
	return cfg, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	cfg, err := loadConfig()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	// ctx is cancelled on Ctrl+C or "docker stop".
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	slog.Info("build-service started", "registry", cfg.registry, "build_timeout", cfg.buildTimeout)
	consume(ctx, cfg.rabbitURL, func(_ context.Context, d amqp.Delivery) {
		// Not acknowledged on purpose: nothing is built yet, so the job must not be lost.
		slog.Info("job received", "body", string(d.Body))
	})
	slog.Info("build-service stopped")
}
