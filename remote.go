package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type remoteState struct {
	Exists bool   `json:"exists"`
	URL    string `json:"url"`
}

type remoteRequest struct {
	URL      string `json:"url"`
	Name     string `json:"name"`
	Private  *bool  `json:"private"`
	Branch   string `json:"branch"`
	Username string `json:"username"`
	Token    string `json:"token"`
}

type githubAPI struct {
	endpoint string
	client   *http.Client
}

var githubRepositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

func newGitHubAPI() githubAPI {
	return githubAPI{
		endpoint: "https://api.github.com/user/repos",
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func validateHTTPSRemote(value string) (string, error) {
	value = strings.TrimSpace(value)
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.ForceQuery || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Contains(value, "#") ||
		strings.ContainsAny(parsed.Hostname(), "*%") || strings.ContainsAny(parsed.Path, "\x00\r\n") ||
		parsed.Path == "" || parsed.Path == "/" {
		return "", errors.New("请输入不含账号、密码或 Token 的 HTTPS 仓库地址")
	}
	return parsed.String(), nil
}

func (repo repository) origin(ctx context.Context) remoteState {
	names, err := repo.text(ctx, "remote")
	if err != nil {
		return remoteState{}
	}
	for _, name := range strings.Fields(names) {
		if name == "origin" {
			raw, err := repo.text(ctx, "remote", "get-url", "--push", "--all", "origin")
			if err != nil {
				return remoteState{Exists: true}
			}
			// Never show or use a remote with an embedded secret or multiple destinations.
			if value := strings.TrimSpace(raw); !strings.ContainsAny(value, "\r\n") {
				remote, _ := validateHTTPSRemote(value)
				return remoteState{Exists: true, URL: remote}
			}
			return remoteState{Exists: true}
		}
	}
	return remoteState{}
}

func (repo repository) connectOrigin(ctx context.Context, value string) error {
	remote, err := validateHTTPSRemote(value)
	if err != nil {
		return err
	}
	if repo.origin(ctx).Exists {
		return errors.New("已经设置了 origin，请先确认现有远程仓库")
	}
	_, err = repo.text(ctx, "remote", "add", "origin", remote)
	return err
}

func (repo repository) branchForPush(ctx context.Context, expected string) (string, error) {
	ref, err := repo.text(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", errors.New("请先切换到一个本地分支")
	}
	ref = strings.TrimSuffix(ref, "\n")
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || branch == "" {
		return "", errors.New("请先切换到一个本地分支")
	}
	if expected != branch {
		return "", errors.New("当前分支已变化，请刷新仓库后再推送")
	}
	head, err := repo.text(ctx, "rev-parse", "--verify", ref)
	if err != nil || !objectID.MatchString(strings.TrimSpace(head)) {
		return "", errors.New("请先为当前分支创建一个提交")
	}
	return ref, nil
}

func validateRemoteCredentials(username, token string) error {
	if len(token) > 2048 || len(username) > 200 ||
		strings.ContainsAny(token, "\x00\r\n") || strings.ContainsAny(username, ":\x00\r\n") {
		return errors.New("请输入有效的用户名和访问令牌")
	}
	return nil
}

func (repo repository) pushOrigin(ctx context.Context, branch, expectedURL, username, token string) error {
	ref, err := repo.branchForPush(ctx, branch)
	if err != nil {
		return err
	}
	if err := validateRemoteCredentials(username, token); err != nil {
		return err
	}
	remote := repo.origin(ctx)
	if !remote.Exists {
		return errors.New("请先连接一个远程仓库")
	}
	if remote.URL == "" {
		return errors.New("推送需要一个不含凭据的 HTTPS origin 地址，且只能配置一个推送目标")
	}
	if expectedURL != remote.URL {
		return errors.New("origin 地址已变化，请重新确认推送目标")
	}
	if username == "" {
		username = "x-access-token"
	}
	var environment []string
	if filepath.Base(filepath.Dir(filepath.Dir(repo.git))) == "git-runtime" {
		environment = append(environment, "GIT_EXEC_PATH="+filepath.Join(filepath.Dir(repo.git), "..", "libexec", "git-core"))
	}
	var encoded string
	if token != "" {
		encoded = base64.StdEncoding.EncodeToString([]byte(username + ":" + token))
		environment = append(environment,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http."+remote.URL+".extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+encoded,
		)
	}
	// Keep Git's normal ref checks and tracking setup. Limit this operation to
	// HTTPS, skip hooks and credential helpers, and attach the token only to
	// the destination that was shown to the user.
	_, _, err = repo.runConfigured(ctx, false, 60*time.Second, environment,
		"-c", "protocol.https.allow=always",
		"-c", "credential.helper=",
		"-c", "remote.origin.mirror=false",
		"-c", "http."+remote.URL+".followRedirects=false",
		"-c", "http."+remote.URL+".sslVerify=true",
		"push", "--porcelain", "--no-verify", "--recurse-submodules=no", "--no-follow-tags",
		"--set-upstream", "origin", ref+":"+ref,
	)
	if err != nil {
		return errors.New(redactRemoteError(err.Error(), token, encoded))
	}
	return nil
}

func redactRemoteError(message string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[已隐藏]")
		}
	}
	return message
}

func (api githubAPI) createRepository(ctx context.Context, name string, private bool, token string) (string, error) {
	if !githubRepositoryName.MatchString(name) || name == "." || name == ".." {
		return "", errors.New("仓库名称可使用字母、数字、点、下划线和连字符")
	}
	if token == "" {
		return "", errors.New("请填写 GitHub Personal Access Token")
	}
	if err := validateRemoteCredentials("", token); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Name    string `json:"name"`
		Private bool   `json:"private"`
	}{name, private})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := api.client.Do(request)
	if err != nil {
		return "", errors.New("无法取得 GitHub 的确认，请在 GitHub 检查仓库是否已创建后再重试")
	}
	defer response.Body.Close()
	body := struct {
		CloneURL string `json:"clone_url"`
		Message  string `json:"message"`
		Errors   []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}{}
	if err := json.NewDecoder(io.LimitReader(response.Body, 512*1024)).Decode(&body); err != nil {
		return "", errors.New("无法读取 GitHub 的响应，请检查仓库是否已创建后再重试")
	}
	if response.StatusCode != http.StatusCreated {
		message := body.Message
		for _, item := range body.Errors {
			if item.Message != "" {
				message += "\n" + item.Message
			}
		}
		return "", fmt.Errorf("GitHub 创建仓库失败（%d）：%s", response.StatusCode, redactRemoteError(message, token))
	}
	remote, err := validateHTTPSRemote(body.CloneURL)
	if err != nil || !strings.HasPrefix(remote, "https://github.com/") {
		return "", errors.New("GitHub 已创建仓库，但返回了无法使用的 HTTPS 地址。可在 GitHub 复制仓库地址手动连接")
	}
	return remote, nil
}

func (repo repository) publish(ctx context.Context, api githubAPI, request remoteRequest) error {
	if repo.origin(ctx).Exists {
		return errors.New("当前仓库已经设置 origin，可以直接推送")
	}
	if _, err := repo.branchForPush(ctx, request.Branch); err != nil {
		return err
	}
	private := request.Private == nil || *request.Private
	remote, err := api.createRepository(ctx, request.Name, private, request.Token)
	if err != nil {
		return err
	}
	if err := repo.connectOrigin(ctx, remote); err != nil {
		return fmt.Errorf("GitHub 仓库已创建，配置 origin 失败。仓库地址 %s\n%w", remote, err)
	}
	if err := repo.pushOrigin(ctx, request.Branch, remote, "", request.Token); err != nil {
		return fmt.Errorf("GitHub 仓库已创建并设为 origin。请修正错误后点「推送」重试。\n%w", err)
	}
	return nil
}
