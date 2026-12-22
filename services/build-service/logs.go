package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	chunkSize    = 32 << 10 // bytes; the contract allows 65536 characters
	bufferLimit  = 1 << 20  // bytes waiting to be sent
	sendAttempts = 3
	truncated    = "[log truncated]\n"
)

// logSender collects build output and sends it to core-api in the background,
// once a second or as soon as a full chunk is ready. It is an io.Writer.
type logSender struct {
	core *coreClient
	path string
	seq  int // number of the last chunk; used by the background goroutine only

	mu      sync.Mutex // guards buf and dropped
	buf     []byte
	dropped bool

	full chan struct{} // a full chunk is waiting
	stop chan struct{}
	done chan struct{}
}

func newLogSender(ctx context.Context, core *coreClient, deploymentID string) *logSender {
	s := &logSender{
		core: core,
		path: "/internal/deployments/" + deploymentID + "/logs",
		full: make(chan struct{}, 1),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go s.loop(ctx)
	return s
}

// Write never blocks on the network and never fails, so the build is not slowed
// down. If core-api cannot keep up, the oldest output is thrown away.
func (s *logSender) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.buf = append(s.buf, p...)
	if extra := len(s.buf) - bufferLimit; extra > 0 {
		s.buf = s.buf[extra:]
		s.dropped = true
	}
	ready := len(s.buf) >= chunkSize
	s.mu.Unlock()

	if ready {
		select {
		case s.full <- struct{}{}:
		default: // already signalled
		}
	}
	return len(p), nil
}

// Close sends the rest of the log and waits for it. Nothing may be written afterwards.
func (s *logSender) Close() {
	close(s.stop)
	<-s.done
}

func (s *logSender) loop(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.flush(ctx, false)
		case <-s.full:
			s.flush(ctx, false)
		case <-s.stop:
			s.flush(ctx, true)
			return
		}
	}
}

// take removes the collected output from the buffer. Unless this is the last
// call, a character that has arrived only partly stays for the next one.
func (s *logSender) take(last bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	end := len(s.buf)
	if !last {
		for i := end - 1; i >= 0 && i >= end-utf8.UTFMax; i-- {
			if utf8.RuneStart(s.buf[i]) {
				if !utf8.FullRune(s.buf[i:]) {
					end = i
				}
				break
			}
		}
	}
	// Broken bytes are replaced before splitting: the replacement is longer than a byte.
	text := strings.ToValidUTF8(string(s.buf[:end]), "\uFFFD")
	s.buf = append([]byte(nil), s.buf[end:]...)
	if s.dropped {
		text = truncated + text
		s.dropped = false
	}
	return text
}

func (s *logSender) flush(ctx context.Context, last bool) {
	text := s.take(last)
	for text != "" {
		end := len(text)
		if end > chunkSize {
			end = chunkSize
			for !utf8.RuneStart(text[end]) {
				end--
			}
		}
		s.send(ctx, text[:end])
		text = text[end:]
	}
}

// send tries a few times with the same seq and then gives up: a lost part of
// the log must not fail the build.
func (s *logSender) send(ctx context.Context, chunk string) {
	s.seq++
	body := struct {
		Seq   int    `json:"seq"`
		Chunk string `json:"chunk"`
	}{s.seq, chunk}

	var code int
	var err error
	for attempt := 1; attempt <= sendAttempts && ctx.Err() == nil; attempt++ {
		code, err = s.core.post(ctx, s.path, body)
		// 404: the deployment is deleted; the final status will tell us.
		if err == nil && (code == http.StatusNoContent || code == http.StatusNotFound) {
			return
		}
		if attempt < sendAttempts {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
	slog.Warn("log chunk skipped", "path", s.path, "seq", s.seq, "code", code, "error", err)
}
