package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	cacheTTL    = 5 * time.Second
	coreTimeout = 2 * time.Second
)

var (
	errProjectNotFound = errors.New("project not found")
	errNoDeployment    = errors.New("no ready deployment")
)

// runtimeInfo is the answer of GET /internal/runtime/{slug}.
type runtimeInfo struct {
	ProjectID    string            `json:"project_id"`
	Slug         string            `json:"slug"`
	DeploymentID string            `json:"deployment_id"`
	Image        string            `json:"image"`
	Port         int               `json:"port"`
	Env          map[string]string `json:"env"`
}

type cacheEntry struct {
	info    runtimeInfo
	err     error
	expires time.Time
}

// coreClient asks core-api and remembers answers, errors included, for cacheTTL.
type coreClient struct {
	baseURL string
	token   string
	http    *http.Client

	mu    sync.Mutex
	cache map[string]cacheEntry
	// forgotten grows on every forget, so that an older request in flight does not restore the entry.
	forgotten int
}

func newCoreClient(baseURL, token string) *coreClient {
	return &coreClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: coreTimeout},
		cache:   map[string]cacheEntry{},
	}
}

func (c *coreClient) runtime(slug string) (runtimeInfo, error) {
	c.mu.Lock()
	entry, ok := c.cache[slug]
	forgotten := c.forgotten
	c.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.info, entry.err
	}

	info, err := c.fetch(slug)
	if err != nil && !errors.Is(err, errProjectNotFound) && !errors.Is(err, errNoDeployment) {
		log.Printf("core-api: %s: %v", slug, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.forgotten == forgotten {
		// Anyone can invent slugs, so drop old entries before the map grows too big.
		if len(c.cache) > 1000 {
			for key, old := range c.cache {
				if time.Now().After(old.expires) {
					delete(c.cache, key)
				}
			}
		}
		c.cache[slug] = cacheEntry{info: info, err: err, expires: time.Now().Add(cacheTTL)}
	}
	return info, err
}

func (c *coreClient) forget(slug string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cache, slug)
	c.forgotten++
}

// fetch does not use the browser's context: a closed tab must not put an error into the cache.
func (c *coreClient) fetch(slug string) (runtimeInfo, error) {
	var info runtimeInfo
	req, err := http.NewRequest(http.MethodGet, c.baseURL+"/internal/runtime/"+slug, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
			return runtimeInfo{}, fmt.Errorf("bad answer: %w", err)
		}
		if info.DeploymentID == "" || info.Image == "" || info.Port <= 0 {
			return runtimeInfo{}, errors.New("bad answer: deployment_id, image or port is missing")
		}
		return info, nil
	}

	// The error code matters: a wrong URL also gives 404, and that must not look like a deleted project.
	var body struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusNotFound && body.Error == "project_not_found":
		return info, errProjectNotFound
	case resp.StatusCode == http.StatusConflict && body.Error == "no_ready_deployment":
		return info, errNoDeployment
	}
	return info, fmt.Errorf("status %d", resp.StatusCode)
}
