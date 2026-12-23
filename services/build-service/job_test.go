package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validJob() job {
	return job{
		Version:       1,
		DeploymentID:  "11111111-1111-1111-1111-111111111111",
		ProjectID:     "22222222-2222-2222-2222-222222222222",
		Slug:          "hello",
		RepositoryURL: "https://github.com/owner/repo",
		CommitSHA:     strings.Repeat("A1", 20),
		Dockerfile:    "examples/hello-app/Dockerfile",
	}
}

func parse(t *testing.T, j job) (job, error) {
	t.Helper()
	body, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	return parseJob(body)
}

func TestParseJobValid(t *testing.T) {
	j, err := parse(t, validJob())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := j.image("localhost:5001"), "localhost:5001/hello:a1a1a1a1a1a1"; got != want {
		t.Errorf("image = %q, want %q", got, want)
	}
}

func TestParseJobInvalid(t *testing.T) {
	cases := map[string]func(*job){
		"version":          func(j *job) { j.Version = 2 },
		"deployment_id":    func(j *job) { j.DeploymentID = "../status" },
		"project_id":       func(j *job) { j.ProjectID = "" },
		"slug":             func(j *job) { j.Slug = "Hello/x" },
		"http":             func(j *job) { j.RepositoryURL = "http://github.com/owner/repo" },
		"other host":       func(j *job) { j.RepositoryURL = "https://example.com/owner/repo" },
		"login":            func(j *job) { j.RepositoryURL = "https://user@github.com/owner/repo" },
		"query":            func(j *job) { j.RepositoryURL = "https://github.com/owner/repo?a=1" },
		"extra segment":    func(j *job) { j.RepositoryURL = "https://github.com/owner/repo/tree" },
		"dot repo":         func(j *job) { j.RepositoryURL = "https://github.com/owner/.." },
		"short sha":        func(j *job) { j.CommitSHA = "abc123" },
		"sha is an option": func(j *job) { j.CommitSHA = "--upload-pack=" + strings.Repeat("a", 26) },
		"empty dockerfile": func(j *job) { j.Dockerfile = "" },
		"absolute path":    func(j *job) { j.Dockerfile = "/etc/passwd" },
		"parent directory": func(j *job) { j.Dockerfile = "app/../../Dockerfile" },
		"backslash":        func(j *job) { j.Dockerfile = `..\Dockerfile` },
		"zero byte":        func(j *job) { j.Dockerfile = "Dockerfile\x00" },
	}
	for name, change := range cases {
		j := validJob()
		change(&j)
		if _, err := parse(t, j); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := parseJob([]byte("not json")); err == nil {
		t.Error("not json: accepted")
	}
}

func TestFindDockerfile(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{filepath.Join(repo, "app"), outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(repo, "app", "Dockerfile"), filepath.Join(outside, "Dockerfile")} {
		if err := os.WriteFile(file, []byte("FROM scratch\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"inner":          "app",
		"file-escape":    filepath.Join(outside, "Dockerfile"),
		"dir-escape":     outside,
		"app/up":         "../..",
		"outside-return": filepath.Join(outside, "back"),
	}
	links["../outside/back"] = filepath.Join(repo, "app", "Dockerfile")
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}

	cases := map[string]error{
		"app/Dockerfile":             nil,
		"inner/Dockerfile":           nil,
		"missing/Dockerfile":         errNoDockerfile,
		"app":                        errNoDockerfile,
		"file-escape":                errOutsideRepository,
		"dir-escape/Dockerfile":      errOutsideRepository,
		"dir-escape/back":            errOutsideRepository,
		"app/up/outside/Dockerfile":  errOutsideRepository,
		"app/up/repo/app/Dockerfile": nil,
	}
	for path, want := range cases {
		if _, _, err := findDockerfile(repo, path); err != want {
			t.Errorf("%s: error = %v, want %v", path, err, want)
		}
	}
}
