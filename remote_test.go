package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishKeepsOriginAfterPushCannotStart(t *testing.T) {
	ctx := context.Background()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for a local repository fixture")
	}
	path := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "--no-gpg-sign", "-m", "Initial commit"},
		{"config", "url.https://other.example.invalid/.insteadOf", "https://github.com/"},
	} {
		cmd := exec.CommandContext(ctx, git, append([]string{"-C", path}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setting up Git fixture: %v\n%s", err, output)
		}
	}
	repo := repository{path: path, git: git}
	calls := 0
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/user/repos" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected GitHub API request")
		}
		var payload struct {
			Name    string `json:"name"`
			Private bool   `json:"private"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Name != "project" || !payload.Private {
			t.Errorf("expected creation of a private repository, got %+v (%v)", payload, err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"clone_url":"https://github.com/account/project.git"}`))
	}))
	defer endpoint.Close()
	api := githubAPI{endpoint: endpoint.URL + "/user/repos", client: endpoint.Client()}
	request := remoteRequest{Name: "project", Branch: "main", Token: "test-token"}
	if err := repo.publish(ctx, api, request); err == nil || !strings.Contains(err.Error(), "origin 地址已变化") {
		t.Fatalf("expected rewritten push target to be rejected after creation, got %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(path, ".git", "config"))
	if err != nil || !strings.Contains(string(raw), "url = https://github.com/account/project.git") ||
		strings.Contains(string(raw), request.Token) {
		t.Fatalf("expected original origin to remain with no persisted token: %v", err)
	}
	if err := repo.publish(ctx, api, request); err == nil || !strings.Contains(err.Error(), "已经设置") || calls != 1 {
		t.Fatalf("retry must not create another repository: err=%v, requests=%d", err, calls)
	}
}

func TestHTTPSRemoteRejectsCredentialsAndUnsupportedProtocols(t *testing.T) {
	for _, value := range []string{
		"/local/repository", "ssh://git@example.invalid/project", "http://example.invalid/project",
		"https://name:secret@example.invalid/project", "https://example.invalid/project?token=secret",
		"https://example.invalid/project#secret", "https://example.invalid/",
	} {
		if _, err := validateHTTPSRemote(value); err == nil {
			t.Errorf("unexpectedly accepted invalid remote: %s", value)
		}
	}
	const expected = "https://github.com/account/repo.git"
	if actual, err := validateHTTPSRemote(expected); err != nil || actual != expected {
		t.Fatalf("expected a valid HTTPS URL, got %q (%v)", actual, err)
	}
}
