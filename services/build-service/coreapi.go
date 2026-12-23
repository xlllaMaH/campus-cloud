package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// errJobGone means core-api no longer expects a result for this deployment.
var errJobGone = errors.New("deployment is deleted or already finished")

type coreClient struct {
	url   string
	token string
	http  *http.Client
}

func newCoreClient(url, token string) *coreClient {
	return &coreClient{
		url:   url,
		token: token,
		http: &http.Client{
			Timeout: 10 * time.Second,
			// The internal API never redirects, so the token is not sent anywhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type statusUpdate struct {
	Status string `json:"status"`
	Image  string `json:"image,omitempty"`
	Error  string `json:"error,omitempty"`
}

// post sends body as JSON and returns the response code.
func (c *coreClient) post(ctx context.Context, path string, body any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Token", c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	// Reading the body lets the connection be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, nil
}

// sendStatus retries until core-api accepts the status (nil) or refuses the
// job (errJobGone). Any other error means ctx was cancelled.
func (c *coreClient) sendStatus(ctx context.Context, deploymentID string, update statusUpdate) error {
	pause := time.Second
	for {
		code, err := c.post(ctx, "/internal/deployments/"+deploymentID+"/status", update)
		switch {
		case err == nil && code == http.StatusOK:
			return nil
		case err == nil && (code == http.StatusNotFound || code == http.StatusConflict):
			return errJobGone
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			err = fmt.Errorf("unexpected response code %d", code)
		}
		slog.Error("status not accepted, will retry",
			"deployment_id", deploymentID, "status", update.Status, "error", err, "pause", pause)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		pause = min(pause*2, 30*time.Second)
	}
}
