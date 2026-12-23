package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	pullTimeout   = 5 * time.Minute
	dockerTimeout = 30 * time.Second
	retryPause    = 30 * time.Second // after a failed start of the same deployment
	checkPeriod   = 5 * time.Second  // how often Docker is asked about crashed apps
)

var (
	errBusy        = errors.New("too many running apps")
	errStartFailed = errors.New("app failed to start")
	errStarting    = errors.New("app is starting")
)

// operation is a long Docker action on one app. Only one runs at a time, the others wait for done.
type operation struct {
	start  bool // a start leaves the current version alone, so it keeps serving meanwhile
	remove bool // the project is being deleted
	done   chan struct{}
	err    error // read only after done is closed
}

// app is the state of one slug. All fields are guarded by Manager.mu.
type app struct {
	// cur is the version that serves requests, running or asleep. It is never changed, only replaced.
	cur *appContainer
	op  *operation

	active     int // requests in progress, open WebSockets included
	lastActive time.Time

	failedDeployment string
	failedAt         time.Time
	down             bool // the last start left nothing to serve
}

// Manager starts and stops containers and remembers which one serves each slug.
type Manager struct {
	rt           Runtime
	startTimeout time.Duration
	idleTimeout  time.Duration
	maxActive    int
	// probe waits until the app answers. Tests replace it.
	probe func(ctx context.Context, c appContainer) error

	mu   sync.Mutex // never held during Docker calls
	apps map[string]*app
}

func newManager(rt Runtime, startTimeout, idleTimeout time.Duration, maxActive int) *Manager {
	m := &Manager{rt: rt, startTimeout: startTimeout, idleTimeout: idleTimeout, maxActive: maxActive, apps: map[string]*app{}}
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

// use counts one more request. The caller holds mu and must call release when the request is over.
func (m *Manager) use(a *app) (addr string, release func()) {
	a.active++
	return address(*a.cur), func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		a.active--
		a.lastActive = time.Now()
	}
}

// Acquire returns the address of a ready container, starting one if needed.
//
// While an old version is running, it serves requests and the new one starts in the background.
// If the old one is asleep, requests wait for the new one. With wait set to false
// such a request gets errStarting at once, and the start goes on without it.
func (m *Manager) Acquire(ctx context.Context, info runtimeInfo, wait bool) (string, func(), error) {
	for {
		m.mu.Lock()
		a := m.app(info.Slug)
		// The slug of a deleted project was taken by another one: that container is not an old version.
		if a.op == nil && a.cur != nil && a.cur.ProjectID != info.ProjectID {
			a.cur, a.failedDeployment = nil, ""
		}
		failed := a.failedDeployment == info.DeploymentID && time.Since(a.failedAt) < retryPause

		if a.cur != nil && a.cur.Running && a.cur.ProjectID == info.ProjectID && (a.op == nil || a.op.start) {
			if a.cur.DeploymentID != info.DeploymentID && a.op == nil && !failed {
				m.begin(a, info, nil)
			}
			addr, release := m.use(a)
			m.mu.Unlock()
			return addr, release, nil
		}

		op := a.op
		if op == nil {
			var wake *appContainer
			if failed {
				// The new version is broken: wake the old one, if there is one.
				// A waiting page reloads itself: after the old one failed too it must show the error,
				// not start the old one again and again.
				if a.cur == nil || a.cur.DeploymentID == info.DeploymentID || (!wait && a.down) {
					m.mu.Unlock()
					return "", nil, errStartFailed
				}
				wake = a.cur
			}
			if !m.hasRoom(a) {
				m.mu.Unlock()
				return "", nil, errBusy
			}
			op = m.begin(a, info, wake)
		}
		m.mu.Unlock()
		if !wait {
			return "", nil, errStarting
		}

		select {
		case <-op.done:
			// Do not start a deleted project again.
			if op.remove {
				return "", nil, errProjectNotFound
			}
			if op.err != nil {
				return "", nil, op.err
			}
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
	}
}

// AcquireRunning serves whatever already runs. It is used when core-api does not answer.
func (m *Manager) AcquireRunning(slug string) (string, func(), bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.apps[slug]
	if a == nil || a.cur == nil || !a.cur.Running || (a.op != nil && !a.op.start) {
		return "", nil, false
	}
	addr, release := m.use(a)
	return addr, release, true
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

// begin starts an operation in the background. The caller holds mu.
// It does not depend on any request: it goes on even if the browser disconnects.
func (m *Manager) begin(a *app, info runtimeInfo, wake *appContainer) *operation {
	op := &operation{start: true, done: make(chan struct{})}
	a.op = op
	go m.start(a, op, info, wake, a.cur, a.failedDeployment == info.DeploymentID)
	return op
}

// start brings up the version described by info, or wakes the old one, and makes it current.
func (m *Manager) start(a *app, op *operation, info runtimeInfo, wake, old *appContainer, retry bool) {
	var c appContainer
	var err error
	failed := false
	if wake != nil {
		c, err = m.run(*wake)
	} else {
		c, err = m.launch(info, old, retry)
		if err != nil {
			failed = true
			log.Printf("%s: start %s: %v", info.Slug, info.DeploymentID, err)
			// The new version did not start and nothing is running: bring the old one back.
			if old != nil && !old.Running && old.DeploymentID != info.DeploymentID {
				c, err = m.run(*old)
			}
		}
	}
	if err != nil {
		log.Printf("%s: start: %v", info.Slug, err)
		err = fmt.Errorf("%w: %v", errStartFailed, err)
	}

	m.mu.Lock()
	if failed {
		a.failedDeployment, a.failedAt = info.DeploymentID, time.Now()
	} else if wake == nil {
		a.failedDeployment = ""
	}
	if err == nil {
		a.cur, a.lastActive = &c, time.Now()
	}
	op.err = err
	a.down = err != nil
	a.op = nil
	close(op.done)
	m.mu.Unlock()

	// Only now, when requests already go to the new version: removing takes a few seconds.
	if err == nil && old != nil && old.ID != c.ID {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		defer cancel()
		m.remove(ctx, *old)
	}
}

// launch reuses the container of this deployment or creates one, and waits until it is ready.
// The old container is left alone: it serves requests until the caller switches to the new one.
func (m *Manager) launch(info runtimeInfo, old *appContainer, retry bool) (appContainer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pullTimeout)
	defer cancel()

	existing, err := m.rt.List(ctx, info.Slug)
	if err != nil {
		return appContainer{}, err
	}
	var target *appContainer
	for _, c := range existing {
		same := c.DeploymentID == info.DeploymentID && c.ProjectID == info.ProjectID
		switch {
		case same && !(retry && !c.Running):
			target = &c
		case same || old == nil || c.ID != old.ID:
			// A failed attempt or a leftover: its logs are not needed any more.
			m.remove(ctx, c)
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

	return m.run(*target)
}

// run starts a container and waits until it answers. A container that does not is stopped,
// but kept: the user needs its logs.
func (m *Manager) run(c appContainer) (appContainer, error) {
	// START_TIMEOUT does not include the image download.
	ctx, cancel := context.WithTimeout(context.Background(), m.startTimeout)
	defer cancel()
	err := m.rt.Start(ctx, c.ID)
	if err == nil {
		err = m.probe(ctx, c)
	}
	if err != nil {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), dockerTimeout)
		defer cancelStop()
		if stopErr := m.rt.Stop(stopCtx, c.ID); stopErr != nil {
			log.Printf("%s: stop: %v", c.Slug, stopErr)
		}
		return appContainer{}, err
	}
	c.Running = true
	return c, nil
}

func (m *Manager) remove(ctx context.Context, c appContainer) {
	if err := m.rt.Remove(ctx, c.ID); err != nil {
		log.Printf("%s: remove %s: %v", c.Slug, c.Name, err)
	}
}

// asleep returns a copy of a container marked as stopped.
func asleep(c appContainer) *appContainer {
	c.Running = false
	return &c
}

// Monitor stops idle apps and notices crashed ones until ctx is done.
func (m *Manager) Monitor(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastCheck := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m.stopIdle()
		if time.Since(lastCheck) >= checkPeriod {
			lastCheck = time.Now()
			m.checkAll()
		}
	}
}

// stopIdle stops, but does not remove, containers without requests for idleTimeout.
func (m *Manager) stopIdle() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		if a.cur == nil || !a.cur.Running || a.op != nil || a.active > 0 || time.Since(a.lastActive) < m.idleTimeout {
			continue
		}
		// From this moment requests wait for the stop to finish and then start the app again.
		op := &operation{done: make(chan struct{})}
		a.op = op
		go m.stop(a, op, *a.cur)
	}
}

func (m *Manager) stop(a *app, op *operation, c appContainer) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()
	err := m.rt.Stop(ctx, c.ID)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		log.Printf("%s: stop: %v", c.Slug, err)
		a.lastActive = time.Now() // try again later
	} else {
		a.cur = asleep(c)
	}
	a.op = nil
	close(op.done)
}

func (m *Manager) checkAll() {
	m.mu.Lock()
	var slugs []string
	for slug := range m.apps {
		slugs = append(slugs, slug)
	}
	m.mu.Unlock()
	for _, slug := range slugs {
		m.Check(slug)
	}
}

// Check marks an app as stopped if its container is not running, so the next request starts it again.
func (m *Manager) Check(slug string) {
	m.mu.Lock()
	a := m.apps[slug]
	if a == nil || a.cur == nil || !a.cur.Running || a.op != nil {
		m.mu.Unlock()
		return
	}
	seen := a.cur
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()
	running, err := m.rt.Running(ctx, seen.ID)
	if err != nil || running {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// Nothing must have happened to the app while Docker was answering.
	if a.cur == seen && a.op == nil {
		log.Printf("%s: container %s is not running", slug, seen.Name)
		a.cur = asleep(*seen)
	}
}

// Known reports whether the gateway may still have containers of this slug.
func (m *Manager) Known(slug string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.apps[slug]
	return a != nil && (a.cur != nil || a.failedDeployment != "")
}

// Delete removes all containers of a project. It waits for a running operation first,
// otherwise a start in progress would leave a container behind.
func (m *Manager) Delete(ctx context.Context, slug string) error {
	var a *app
	var op *operation
	for op == nil {
		m.mu.Lock()
		a = m.app(slug)
		busy := a.op
		if busy == nil {
			op = &operation{remove: true, done: make(chan struct{})}
			a.op = op
		}
		m.mu.Unlock()
		if busy != nil {
			select {
			case <-busy.done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	// Not ctx: a disconnected caller must not leave the job half done.
	dockerCtx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()
	containers, err := m.rt.List(dockerCtx, slug)
	for _, c := range containers {
		err = errors.Join(err, m.rt.Remove(dockerCtx, c.ID))
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		a.cur, a.failedDeployment = nil, ""
	}
	a.op = nil
	close(op.done)
	return err
}

// Logs writes the logs of the newest version, even of one that failed to start.
// Nothing is written if there is no container.
func (m *Manager) Logs(ctx context.Context, slug string, tail int, w io.Writer) error {
	containers, err := m.rt.List(ctx, slug)
	if err != nil || len(containers) == 0 {
		return err
	}
	return m.rt.Logs(ctx, containers[len(containers)-1].ID, tail, w) // the list is oldest first
}

// Recover takes over the containers left from the previous run of the gateway.
func (m *Manager) Recover(ctx context.Context) error {
	all, err := m.rt.List(ctx, "")
	if err != nil {
		return err
	}
	m.mu.Lock()
	var extra []appContainer
	for _, c := range all { // oldest first
		a := m.app(c.Slug)
		switch {
		case a.cur == nil:
			a.cur, a.lastActive = &c, time.Now()
		case c.Running && !a.cur.Running:
			a.cur = &c
		case c.Running:
			// Two running versions: the older one was serving. core-api will say if it is time to switch.
			extra = append(extra, c)
		}
	}
	m.mu.Unlock()
	for _, c := range extra {
		if err := m.rt.Stop(ctx, c.ID); err != nil {
			log.Printf("%s: stop: %v", c.Slug, err)
		}
	}
	return nil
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
