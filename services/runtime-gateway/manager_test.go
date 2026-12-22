package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRuntime keeps containers in memory.
type fakeRuntime struct {
	mu         sync.Mutex
	containers []appContainer
	created    atomic.Int32
}

func (f *fakeRuntime) EnsureImage(context.Context, string) error { return nil }

func (f *fakeRuntime) Create(_ context.Context, info runtimeInfo) (appContainer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created.Add(1)
	c := appContainer{ID: containerName(info.Slug, info.DeploymentID), Name: containerName(info.Slug, info.DeploymentID),
		Slug: info.Slug, ProjectID: info.ProjectID, DeploymentID: info.DeploymentID, Port: info.Port}
	f.containers = append(f.containers, c)
	return c, nil
}

func (f *fakeRuntime) set(id string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.containers {
		if f.containers[i].ID == id {
			f.containers[i].Running = running
		}
	}
}

func (f *fakeRuntime) Start(_ context.Context, id string) error { f.set(id, true); return nil }
func (f *fakeRuntime) Stop(_ context.Context, id string) error  { f.set(id, false); return nil }

func (f *fakeRuntime) Running(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.containers, func(c appContainer) bool { return c.ID == id && c.Running }), nil
}

func (f *fakeRuntime) List(_ context.Context, slug string) ([]appContainer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var list []appContainer
	for _, c := range f.containers {
		if slug == "" || c.Slug == slug {
			list = append(list, c)
		}
	}
	return list, nil
}

func (f *fakeRuntime) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers = slices.DeleteFunc(f.containers, func(c appContainer) bool { return c.ID == id })
	return nil
}

func (f *fakeRuntime) Logs(context.Context, string, int, io.Writer) error { return nil }

var testInfo = runtimeInfo{ProjectID: "p1", Slug: "hello", DeploymentID: "11111111-aaaa", Image: "img", Port: 8000}

func TestParallelRequestsStartOnce(t *testing.T) {
	rt := &fakeRuntime{}
	m := newManager(rt, time.Second, time.Minute, 5)
	ready := make(chan struct{})
	m.probe = func(context.Context, appContainer) error { <-ready; return nil }

	// The first request disconnects while the app is still starting.
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error)
	go func() { _, _, err := m.Acquire(ctx, testInfo, true); first <- err }()
	for rt.created.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first request: %v", err)
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := m.Acquire(context.Background(), testInfo, true); err != nil {
				t.Error(err)
			}
		}()
	}
	close(ready)
	wg.Wait()
	if n := rt.created.Load(); n != 1 {
		t.Fatalf("created %d containers, want 1", n)
	}
}

func TestIdleMonitorKeepsBusyContainer(t *testing.T) {
	rt := &fakeRuntime{}
	m := newManager(rt, time.Second, time.Nanosecond, 5)
	m.probe = func(context.Context, appContainer) error { return nil }
	running := func() bool {
		ok, _ := rt.Running(context.Background(), containerName(testInfo.Slug, testInfo.DeploymentID))
		return ok
	}

	_, release, err := m.Acquire(context.Background(), testInfo, true)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	m.stopIdle()
	time.Sleep(10 * time.Millisecond)
	if !running() {
		t.Fatal("stopped during a request")
	}

	release()
	time.Sleep(time.Millisecond)
	m.stopIdle()
	for deadline := time.Now().Add(time.Second); running(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("idle container was not stopped")
		}
	}
}
