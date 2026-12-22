package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// queueName and the queue settings are fixed by the contract: core-api declares the same queue.
const queueName = "build.jobs"

// consume passes jobs to handle one at a time until ctx is cancelled.
// It reconnects forever, so RabbitMQ may start later or restart.
func consume(ctx context.Context, url string, handle func(context.Context, amqp.Delivery)) {
	pause := time.Second
	for ctx.Err() == nil {
		connected, err := consumeOnce(ctx, url, handle)
		if ctx.Err() != nil {
			return
		}
		if connected {
			pause = time.Second
		}
		slog.Error("rabbitmq connection failed, will retry", "error", err, "pause", pause)

		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		pause = min(pause*2, 30*time.Second)
	}
}

// consumeOnce serves one connection. connected tells whether consuming had started.
func consumeOnce(ctx context.Context, url string, handle func(context.Context, amqp.Delivery)) (connected bool, err error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return false, err
	}
	// Closing the connection returns unacknowledged jobs to the queue.
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		return false, err
	}
	// durable=true, no autoDelete, not exclusive, no arguments.
	if _, err := ch.QueueDeclare(queueName, true, false, false, false, nil); err != nil {
		return false, err
	}
	// prefetch=1: RabbitMQ sends the next job only after the current one is acknowledged.
	if err := ch.Qos(1, 0, false); err != nil {
		return false, err
	}
	// autoAck=false: every job is acknowledged by hand.
	deliveries, err := ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		return false, err
	}
	slog.Info("waiting for jobs", "queue", queueName)

	for {
		select {
		case <-ctx.Done():
			return true, nil
		case delivery, ok := <-deliveries:
			// The library closes this channel when the connection or AMQP channel dies.
			if !ok {
				return true, errors.New("delivery channel closed")
			}
			handle(ctx, delivery)
		}
	}
}
