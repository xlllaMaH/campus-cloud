package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const pullTimeout = 5 * time.Minute

var (
	errBusy        = errors.New("too many running apps")
	errStartFailed = errors.New("app failed to start")
)

// operation is a long Docker action on one app. Only one runs at a time, the others wait for done.
type operation struct {
	done chan struct{}
	err  error // read only after done is closed
}

// app is the state of one slug. All fields are guarded by Manager.mu.
type app struct {
	// cur is the version that serves requests, running or asleep. It is never changed, only replaced.
	cur *appContainer
	op  *operation
}

// Manager starts containers and remembers which one serves each slug.
type Manager struct {
	rt           Runtime
	startTimeout time.Duration
	maxActive    int
	// probe waits until the app answers. Tests replace it.
	probe func(ctx context.Context, c appContainer) error

	mu   sync.Mutex // never held during Docker calls
	apps map[string]*app
}

func newManager(rt Runtime, startTimeout time.Duration, maxActive int) *Manager {
	m := &Manager{rt: rt, startTimeout: startTimeout, maxActive: maxActive, apps: map[string]*app{}}
	m.probe = m.waitReady
	return m
}

func (m *Manager) app(slug string) *app {
	a := m.apps[slug]
	if a == nil {
		a = &app{}
		m.apps[slug] = a
	}
	return a
}

// Acquire returns the address of a ready container, starting one if needed.
func (m *Manager) Acquire(ctx context.Context, info runtimeInfo) (string, error) {
	for {
		m.mu.Lock()
		a := m.app(info.Slug)
		if cur := a.cur; cur != nil && cur.Running && cur.DeploymentID == info.DeploymentID && cur.ProjectID == info.ProjectID {
			m.mu.Unlock()
			return address(*cur), nil
		}
		op := a.op
		if op == nil {
			if !m.hasRoom(a) {
				m.mu.Unlock()
				return "", errBusy
			}
			op = &operation{done: make(chan struct{})}
			a.op = op
			// The start does not depend on ctx: it goes on even if this browser disconnects.
			go m.start(a, op, info)
		}
		m.mu.Unlock()

		select {
		case <-op.done:
			if op.err != nil {
				return "", op.err
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// hasRoom reports whether one more app may run. A new version of a running app always may.
func (m *Manager) hasRoom(target *app) bool {
	if target.cur != nil && target.cur.Running {
		return true
	}
	active := 0
	for _, a := range m.apps {
		// An operation on a stopped app is a start, so it takes a place too.
		if a.op != nil || (a.cur != nil && a.cur.Running) {
			active++
		}
	}
	return active < m.maxActive
}

// start brings up the version described by info and makes it current.
func (m *Manager) start(a *app, op *operation, info runtimeInfo) {
	c, err := m.launch(info)
	if err != nil {
		log.Printf("%s: start %s: %v", info.Slug, info.DeploymentID, err)
		err = fmt.Errorf("%w: %v", errStartFailed, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		a.cur = &c
	}
	op.err = err
	a.op = nil
	close(op.done)
}

// launch reuses the container of this deployment or creates one, and waits until it is ready.
// Containers of other versions are removed only after that.
func (m *Manager) launch(info runtimeInfo) (appContainer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pullTimeout)
	defer cancel()

	existing, err := m.rt.List(ctx, info.Slug)
	if err != nil {
		return appContainer{}, err
	}
	var target *appContainer
	for _, c := range existing {
		// The project id matters: a deleted project's slug may be taken by another one.
		if c.DeploymentID == info.DeploymentID && c.ProjectID == info.ProjectID {
			target = &c
		}
	}
	if target == nil {
		if err := m.rt.EnsureImage(ctx, info.Image); err != nil {
			return appContainer{}, fmt.Errorf("image %s: %w", info.Image, err)
		}
		c, err := m.rt.Create(ctx, info)
		if err != nil {
			return appContainer{}, fmt.Errorf("create: %w", err)
		}
		target = &c
	}

	// START_TIMEOUT does not include the image download.
	startCtx, cancelStart := context.WithTimeout(context.Background(), m.startTimeout)
	defer cancelStart()
	err = m.rt.Start(startCtx, target.ID)
	if err == nil {
		err = m.probe(startCtx, *target)
	}
	if err != nil {
		// Stopped but kept: the user needs its logs.
		if stopErr := m.rt.Stop(ctx, target.ID); stopErr != nil {
			log.Printf("%s: stop: %v", info.Slug, stopErr)
		}
		return appContainer{}, err
	}
	target.Running = true

	for _, c := range existing {
		if c.ID != target.ID {
			if err := m.rt.Remove(ctx, c.ID); err != nil {
				log.Printf("%s: remove %s: %v", info.Slug, c.Name, err)
			}
		}
	}
	return *target, nil
}

func address(c appContainer) string {
	return net.JoinHostPort(c.Name, strconv.Itoa(c.Port))
}

// waitReady asks GET / until any HTTP answer comes. A container that exits fails at once.
func (m *Manager) waitReady(ctx context.Context, c appContainer) error {
	client := &http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DisableKeepAlives: true},
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address(c)+"/", nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			return nil
		}
		if running, err := m.rt.Running(ctx, c.ID); err == nil && !running {
			return errors.New("container exited")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("no answer on port %d within %s", c.Port, m.startTimeout)
		case <-ticker.C:
		}
	}
}
