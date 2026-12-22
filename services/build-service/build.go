package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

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
		if b.reportInvalid(ctx, j.DeploymentID, err) {
			ack(d)
		}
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

// reportInvalid marks the deployment of a broken job as failed, otherwise it
// would stay queued forever. Without a valid ID there is nobody to report to.
// It returns false if the service is stopping and the job must stay in the queue.
func (b *builder) reportInvalid(ctx context.Context, deploymentID string, cause error) bool {
	if !uuidPattern.MatchString(deploymentID) {
		return true
	}
	reason := "invalid job: " + cause.Error()
	// A JSON error may quote a long value from the message.
	reason = reason[:min(len(reason), 200)]
	err := b.core.sendStatus(ctx, deploymentID, statusUpdate{Status: "failed", Error: reason})
	return err == nil || errors.Is(err, errJobGone)
}

// run reports the progress of a job to core-api. It returns nil when the final
// status is accepted.
func (b *builder) run(ctx context.Context, j job) error {
	if err := b.core.sendStatus(ctx, j.DeploymentID, statusUpdate{Status: "building"}); err != nil {
		return err
	}

	logs := newLogSender(ctx, b.core, j.DeploymentID)
	update := statusUpdate{Status: "ready", Image: j.image(b.cfg.registry)}
	// One time limit for fetch, build and push together.
	buildCtx, cancel := context.WithTimeout(ctx, b.cfg.buildTimeout)
	defer cancel()
	if err := b.build(buildCtx, j, logs); err != nil {
		if errors.Is(buildCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("build timed out after %s", shortDuration(b.cfg.buildTimeout))
		}
		update = statusUpdate{Status: "failed", Error: err.Error()}
		fmt.Fprintln(logs, "Build failed:", err)
	}
	// The whole log has to arrive before the final status.
	logs.Close()
	// The service is stopping: the job will be built again, so report nothing.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return b.core.sendStatus(ctx, j.DeploymentID, update)
}

// build clones the repository, builds the image and publishes it. The text of a
// returned error is the short reason shown to the user; details are in the log.
func (b *builder) build(ctx context.Context, j job, logs io.Writer) error {
	w, err := newWorkspace(logs)
	if err != nil {
		fmt.Fprintln(logs, err)
		return errors.New("cannot create a temporary directory")
	}
	defer w.remove()

	if err := fetch(ctx, w, j); err != nil {
		fmt.Fprintln(logs, err)
		return errors.New("git fetch failed")
	}
	file, dir, err := findDockerfile(w.repo, j.Dockerfile)
	if err != nil {
		return err
	}
	image := j.image(b.cfg.registry)
	// provenance=false: push a plain image instead of an image index with attestations.
	if err := w.run(ctx, "docker", "build", "--progress=plain", "--provenance=false", "-t", image, "-f", file, dir); err != nil {
		fmt.Fprintln(logs, err)
		return errors.New("docker build failed")
	}
	if err := w.runWithRetries(ctx, "docker", "push", image); err != nil {
		fmt.Fprintln(logs, err)
		return errors.New("docker push failed")
	}
	return nil
}

// fetch downloads exactly the requested commit, without history.
func fetch(ctx context.Context, w *workspace, j job) error {
	if err := w.run(ctx, "git", "init", "--quiet"); err != nil {
		return err
	}
	if err := w.run(ctx, "git", "remote", "add", "origin", j.RepositoryURL); err != nil {
		return err
	}
	// Only the steps that use the network are repeated.
	if err := w.runWithRetries(ctx, "git", "fetch", "--depth", "1", "origin", j.CommitSHA); err != nil {
		return err
	}
	return w.run(ctx, "git", "checkout", "--quiet", "FETCH_HEAD")
}

// shortDuration prints 10m instead of 10m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// ack removes a finished job from the queue.
func ack(d amqp.Delivery) {
	// It fails only when the connection is gone; RabbitMQ then delivers the job again.
	if err := d.Ack(false); err != nil {
		slog.Error("job acknowledgement failed", "error", err)
	}
}
