package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	amqp "github.com/rabbitmq/amqp091-go"
)

type builder struct {
	cfg  config
	core *coreClient
}

// handle runs one job from the queue. The job is acknowledged only when it is
// finished; otherwise RabbitMQ delivers it again.
func (b *builder) handle(ctx context.Context, d amqp.Delivery) {
	j, err := parseJob(d.Body)
	if err != nil {
		// A broken job stays broken: drop it instead of receiving it again and again.
		slog.Error("invalid job dropped", "error", err, "body", string(d.Body))
		ack(d)
		return
	}
	log := slog.With("deployment_id", j.DeploymentID)
	log.Info("job received", "image", j.image(b.cfg.registry))

	err = b.run(ctx, j)
	switch {
	case errors.Is(err, errJobGone):
		log.Info("job dropped", "reason", err)
	case err != nil:
		// The service is stopping: leave the job in the queue.
		log.Info("job interrupted", "error", err)
		return
	default:
		log.Info("job finished")
	}
	ack(d)
}

// run reports the progress of a job to core-api. It returns nil when the final
// status is accepted.
func (b *builder) run(ctx context.Context, j job) error {
	if err := b.core.sendStatus(ctx, j.DeploymentID, statusUpdate{Status: "building"}); err != nil {
		return err
	}
	logs := newLogSender(ctx, b.core, j.DeploymentID)
	fmt.Fprintln(logs, "Build is not implemented yet")
	// The whole log has to arrive before the final status.
	logs.Close()

	return b.core.sendStatus(ctx, j.DeploymentID, statusUpdate{Status: "failed", Error: "not implemented"})
}

// ack removes a finished job from the queue.
func ack(d amqp.Delivery) {
	// It fails only when the connection is gone; RabbitMQ then delivers the job again.
	if err := d.Ack(false); err != nil {
		slog.Error("job acknowledgement failed", "error", err)
	}
}
