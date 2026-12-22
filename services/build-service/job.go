package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// job is one message of the build.jobs queue, see the contract.
type job struct {
	Version       int    `json:"version"`
	DeploymentID  string `json:"deployment_id"`
	ProjectID     string `json:"project_id"`
	Slug          string `json:"slug"`
	RepositoryURL string `json:"repository_url"`
	CommitSHA     string `json:"commit_sha"`
	Dockerfile    string `json:"dockerfile"`
}

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	// Only the plain form: no login, port, query, fragment or extra path segments.
	repoPattern = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// parseJob decodes a message and checks every field, because the values end up
// in git and docker arguments, file paths and URLs.
func parseJob(body []byte) (job, error) {
	var j job
	if err := json.Unmarshal(body, &j); err != nil {
		return j, fmt.Errorf("invalid JSON: %w", err)
	}
	j.CommitSHA = strings.ToLower(j.CommitSHA)

	switch {
	case j.Version != 1:
		return j, fmt.Errorf("unsupported version %d", j.Version)
	case !uuidPattern.MatchString(j.DeploymentID):
		return j, errors.New("deployment_id is not a UUID")
	case !uuidPattern.MatchString(j.ProjectID):
		return j, errors.New("project_id is not a UUID")
	case !slugPattern.MatchString(j.Slug):
		return j, errors.New("invalid slug")
	case !validRepositoryURL(j.RepositoryURL):
		return j, errors.New("repository_url must be https://github.com/<owner>/<repo>")
	case !shaPattern.MatchString(j.CommitSHA):
		return j, errors.New("commit_sha must be 40 hex characters")
	case !validDockerfilePath(j.Dockerfile):
		return j, errors.New("dockerfile must be a relative path inside the repository")
	}
	return j, nil
}

func validRepositoryURL(url string) bool {
	return repoPattern.MatchString(url) && !strings.HasSuffix(url, "/.") && !strings.HasSuffix(url, "/..")
}

func validDockerfilePath(path string) bool {
	return path != "" &&
		!strings.HasPrefix(path, "/") &&
		!strings.ContainsAny(path, "\\\x00") &&
		!slices.Contains(strings.Split(path, "/"), "..")
}

// image is the name the built image is published under.
func (j job) image(registry string) string {
	return registry + "/" + j.Slug + ":" + j.CommitSHA[:12]
}
