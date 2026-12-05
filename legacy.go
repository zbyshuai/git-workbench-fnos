package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cgi"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const legacyPrefix = "/cgi/ThirdParty/gitworkbench/index.cgi"

var errNoLegacyIdentity = errors.New("旧版飞牛只验证登录状态，未向应用提供账户身份")

type legacyConfig struct {
	RepositoryRoot  string `json:"repositoryRoot,omitempty"`
	ApprovedBrowser string `json:"approvedBrowser,omitempty"`
}

func readLegacyConfig(path string) (legacyConfig, error) {
	var config legacyConfig
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	err = json.Unmarshal(data, &config)
	return config, err
}

func configureLegacy(path, root, browser string) error {
	config, err := readLegacyConfig(path)
	if err != nil {
		return err
	}
	if root = strings.TrimSpace(root); root != "" {
		config.RepositoryRoot = filepath.Clean(root)
		if !volume.MatchString(config.RepositoryRoot) {
			return errors.New("仓库目录请填写飞牛存储卷上的绝对路径，例如 /vol1/项目")
		}
	}
	if browser != "" {
		browser = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(browser), "-", ""))
		if _, err := hex.DecodeString(browser); err != nil || len(browser) != 20 {
			return errors.New("请粘贴 Git Workbench 页面显示的浏览器授权码")
		}
		config.ApprovedBrowser = browser
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".git-workbench-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(config)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func legacyRoots(config legacyConfig) []string {
	roots := filepath.SplitList(os.Getenv("TRIM_DATA_SHARE_PATHS"))
	return append(roots, config.RepositoryRoot,
		"/var/apps/gitworkbench/shares/gitworkbench",
		"/var/apps/gitworkbench/share/gitworkbench",
	)
}

// Only CGI server variables may identify the requester. HTTP_* variables are
// derived from headers, which can also be supplied by the browser.
func legacyAdministrator() (string, error) {
	var account *user.User
	var err error
	if input := os.Getenv("TRIM_USERID"); input != "" {
		if id, err := strconv.ParseUint(input, 10, 32); err != nil || id == 0 {
			return "", errors.New("无法识别飞牛当前登录用户")
		}
		account, err = user.LookupId(input)
	} else if name := os.Getenv("REMOTE_USER"); name != "" {
		account, err = user.Lookup(name)
	} else {
		return "", errNoLegacyIdentity
	}
	if err != nil || account.Uid == "0" {
		return "", errors.New("无法识别飞牛当前登录用户")
	}
	admin, err := user.LookupGroup("Administrators")
	if err != nil {
		return "", errors.New("无法验证飞牛管理员组")
	}
	groups, err := account.GroupIds()
	if err == nil {
		for _, group := range groups {
			if group == admin.Gid {
				return account.Uid, nil
			}
		}
	}
	return "", errors.New("请使用飞牛管理员账号打开 Git Workbench")
}

func browserApprovalCode(token string) (string, error) {
	if len(token) != 64 {
		return "", errors.New("浏览器授权信息缺失，请重新打开 Git Workbench")
	}
	binary, err := hex.DecodeString(token)
	if err != nil {
		return "", errors.New("浏览器授权信息无效，请重新打开 Git Workbench")
	}
	digest := sha256.Sum256(binary)
	return strings.ToUpper(hex.EncodeToString(digest[:10])), nil
}

func legacyBrowserAccess(w http.ResponseWriter, r *http.Request, configPath string, accessCheck bool) bool {
	code, err := browserApprovalCode(strings.TrimPrefix(r.Header.Get("X-Requested-With"), "GitWorkbench "))
	if err != nil {
		fail(w, http.StatusForbidden, err)
		return false
	}
	config, err := readLegacyConfig(configPath)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, errors.New("无法读取应用的浏览器授权配置"))
		return false
	}
	approved := subtle.ConstantTimeCompare([]byte(code), []byte(config.ApprovedBrowser)) == 1
	if accessCheck {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(struct {
			Authorized bool   `json:"authorized"`
			Code       string `json:"code"`
		}{approved, code})
	} else if !approved {
		fail(w, http.StatusForbidden, errors.New("请在飞牛应用中心授权这个浏览器"))
	}
	return approved
}

func runLegacyCGI(socket, configPath string) {
	// Legacy gateways do not consistently supply these standard CGI fields.
	if os.Getenv("SERVER_PROTOCOL") == "" {
		_ = os.Setenv("SERVER_PROTOCOL", "HTTP/1.1")
	}
	if os.Getenv("REQUEST_METHOD") == "" {
		_ = os.Setenv("REQUEST_METHOD", http.MethodGet)
	}
	if uri := os.Getenv("REQUEST_URI"); uri != "" {
		if query := os.Getenv("QUERY_STRING"); query != "" && !strings.Contains(uri, "?") {
			_ = os.Setenv("REQUEST_URI", uri+"?"+query)
		}
	} else if os.Getenv("SCRIPT_NAME") == "" {
		_ = os.Setenv("SCRIPT_NAME", legacyPrefix)
	}
	if err := cgi.Serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setResponseHeaders(w)
		w.Header().Set("Referrer-Policy", "same-origin")
		if r.URL.Path != legacyPrefix && !strings.HasPrefix(r.URL.Path, legacyPrefix+"/") {
			fail(w, http.StatusNotFound, errors.New("请从飞牛桌面打开 Git Workbench"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.ContentLength < 0 || r.ContentLength > 256*1024 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if !sameOrigin(r) {
			fail(w, http.StatusForbidden, errors.New("请选择应用内的操作入口"))
			return
		}
		path := strings.TrimPrefix(r.URL.Path, legacyPrefix)
		switch path {
		case "", "/", "/app.css", "/app.js":
			serveAsset(w, r, path, legacyPrefix)
			return
		}
		accessCheck := path == "/api/access" && r.Method == http.MethodGet
		uid, err := legacyAdministrator()
		switch {
		case errors.Is(err, errNoLegacyIdentity):
			if !legacyBrowserAccess(w, r, configPath, accessCheck) || accessCheck {
				return
			}
			uid = "legacy-approved-browser"
		case err != nil:
			fail(w, http.StatusForbidden, err)
			return
		case accessCheck:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = io.WriteString(w, `{"authorized":true}`)
			return
		}
		if r.Method == http.MethodPost && os.Getenv("CONTENT_LENGTH") == "" {
			r.Body = io.NopCloser(io.LimitReader(os.Stdin, 256*1024+1))
		}
		proxyLegacyCGI(w, r, socket, uid)
	})); err != nil {
		log.Print(err)
		fmt.Print("Status: 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n无法读取飞牛应用请求\n")
	}
}

func sameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && strings.EqualFold(parsed.Host, r.Host)
}

func proxyLegacyCGI(w http.ResponseWriter, r *http.Request, socket, uid string) {
	target := &url.URL{Scheme: "http", Host: "localhost", Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, errors.New("无法读取应用内请求"))
		return
	}
	request.ContentLength = r.ContentLength
	request.Header.Set("X-Trim-Userid", uid)
	request.Header.Set("X-Trim-Isadmin", "true")
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := &net.Dialer{Timeout: 2 * time.Second}
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport, Timeout: 95 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, errors.New("Git Workbench 尚未启动，请在飞牛应用中心检查运行状态"))
		return
	}
	defer response.Body.Close()
	for _, name := range []string{"Content-Type", "Content-Security-Policy", "X-Content-Type-Options", "Cache-Control"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}
