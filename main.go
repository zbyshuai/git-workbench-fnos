package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/index.html web/app.css web/app.js
var frontend embed.FS

type app struct {
	git        string
	prefix     string
	nas        bool
	legacyDirs []string
	github     githubAPI
	mu         sync.Mutex
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8657", "local loopback address")
	socket := flag.String("socket", "", "fnOS gateway Unix socket")
	prefix := flag.String("prefix", "", "fnOS gateway path prefix")
	git := flag.String("git", "git", "path to the Git executable")
	legacyConfigPath := flag.String("legacy-config", "", "repository configuration for the legacy fnOS gateway")
	configure := flag.Bool("configure-legacy", false, "set up the legacy repository directory")
	repoRoot := flag.String("repo-root", "", "administrator-selected legacy repository directory")
	approveBrowser := flag.String("approve-browser", "", "approve the browser from the application settings")
	cgiSocket := flag.String("cgi-socket", "", "forward one authenticated CGI request to the private socket")
	flag.Parse()
	if *cgiSocket != "" {
		runLegacyCGI(*cgiSocket, *legacyConfigPath)
		return
	}
	if *configure {
		if *legacyConfigPath == "" {
			log.Fatal("缺少仓库配置文件路径")
		}
		if err := configureLegacy(*legacyConfigPath, *repoRoot, *approveBrowser); err != nil {
			log.Fatal(err)
		}
		return
	}
	gitPath, err := exec.LookPath(*git)
	if err != nil {
		log.Fatal("无法运行 Git: ", err)
	}
	if output, err := exec.Command(gitPath, "--version").CombinedOutput(); err != nil {
		log.Fatalf("无法启动 Git: %v, %s", err, output)
	}
	handler := &app{git: gitPath, prefix: strings.TrimSuffix(*prefix, "/"), nas: *socket != "", github: newGitHubAPI()}
	socketMode := os.FileMode(0666)
	if *legacyConfigPath != "" {
		if *socket == "" || handler.prefix != legacyPrefix {
			log.Fatal("旧版飞牛需要 CGI 入口和私有 Unix Socket")
		}
		config, err := readLegacyConfig(*legacyConfigPath)
		if err != nil {
			log.Fatal("无法读取仓库配置: ", err)
		}
		handler.legacyDirs = legacyRoots(config)
		socketMode = 0600
	}
	listener, err := openListener(*listen, *socket, socketMode)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 2 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 * 1024,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("Git Workbench listening on %s%s", listener.Addr(), handler.prefix)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
	}
}

func openListener(address, socket string, socketMode os.FileMode) (net.Listener, error) {
	if socket == "" {
		host, _, err := net.SplitHostPort(address)
		if err != nil || (host != "127.0.0.1" && host != "::1") {
			return nil, errors.New("预览服务需要绑定到回环地址")
		}
		return net.Listen("tcp", address)
	}
	if item, err := os.Lstat(socket); err == nil {
		if item.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("网关 Socket 路径已被普通文件占用")
		}
		connection, err := net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			connection.Close()
			return nil, errors.New("服务已在运行")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, socketMode); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func setResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'self'")
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setResponseHeaders(w)
	if !a.nas && !isLocalHost(r.Host) {
		fail(w, 403, errors.New("预览服务仅接受本机访问"))
		return
	}
	if a.nas && (r.Header.Get("X-Trim-Userid") == "" || r.Header.Get("X-Trim-Isadmin") != "true") {
		fail(w, 403, errors.New("请用飞牛管理员账号打开应用"))
		return
	}
	path := r.URL.Path
	if a.prefix != "" && (path == a.prefix || strings.HasPrefix(path, a.prefix+"/")) {
		path = strings.TrimPrefix(path, a.prefix)
	}
	if strings.HasPrefix(path, "/api/") {
		a.api(w, r, path)
		return
	}
	serveAsset(w, r, path, a.prefix)
}

func serveAsset(w http.ResponseWriter, r *http.Request, path, prefix string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	asset, media := "", ""
	switch path {
	case "", "/":
		asset, media = "index.html", "text/html; charset=utf-8"
	case "/app.css":
		asset, media = "app.css", "text/css; charset=utf-8"
	case "/app.js":
		asset, media = "app.js", "text/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := frontend.ReadFile(filepath.Join("web", asset))
	if err != nil {
		http.Error(w, "无法读取页面资源", 500)
		return
	}
	w.Header().Set("Content-Type", media)
	if asset == "index.html" {
		_, _ = io.WriteString(w, strings.ReplaceAll(string(data), "__APP_PREFIX__", prefix))
		return
	}
	_, _ = w.Write(data)
}

func isLocalHost(host string) bool {
	if address, _, err := net.SplitHostPort(host); err == nil {
		host = address
	}
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

func (a *app) api(w http.ResponseWriter, r *http.Request, route string) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		fail(w, 403, errors.New("请选择应用内的操作入口"))
		return
	}
	isRemote := route == "/api/connect" || route == "/api/publish" || route == "/api/push"
	isMutation := route == "/api/switch" || route == "/api/commit" || isRemote
	switch {
	case isMutation && r.Method == http.MethodPost:
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if contentType != "application/json" {
			fail(w, 415, errors.New("需要 JSON 请求"))
			return
		}
	case !isMutation && r.Method == http.MethodGet:
	default:
		fail(w, 405, errors.New("该请求方法不可用"))
		return
	}
	query := r.URL.Query()
	if route == "/api/directories" {
		listing, err := browseDirectories(r.Context(), query.Get("path"), a.nas, a.legacyDirs)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(listing)
		return
	}
	// Serialize mutations and snapshots for the single-user application.
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	repo, err := openRepository(r.Context(), query.Get("repo"), a.git, a.nas, a.legacyDirs)
	if err != nil {
		fail(w, 400, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	var result any
	switch route {
	case "/api/state":
		result, err = repo.state(r.Context())
	case "/api/remote":
		result = repo.origin(r.Context())
	case "/api/history":
		offset, _ := strconv.Atoi(query.Get("offset"))
		if offset < 0 || offset > 100000 {
			fail(w, 400, errors.New("无效的历史分页"))
			return
		}
		result, err = repo.history(r.Context(), offset)
	case "/api/files":
		result, err = repo.revisionFiles(r.Context(), query.Get("revision"))
	case "/api/revision":
		result, err = repo.revisionDetails(r.Context(), query.Get("revision"))
	case "/api/diff":
		var patch string
		var truncated bool
		path, revision := query.Get("file"), query.Get("revision")
		if path == "" {
			fail(w, 400, errors.New("请选择文件"))
			return
		}
		if revision == "" {
			patch, truncated, err = repo.workingDiff(r.Context(), path)
		} else {
			patch, truncated, err = repo.revisionDiff(r.Context(), revision, true, "--patch", "--", path)
		}
		result = struct {
			Patch     string `json:"patch"`
			Truncated bool   `json:"truncated"`
		}{patch, truncated}
	case "/api/switch":
		var body struct {
			Branch string `json:"branch"`
		}
		if err = decodeBody(w, r, &body); err == nil {
			err = repo.switchBranch(r.Context(), body.Branch)
		}
	case "/api/commit":
		var body commitRequest
		if err = decodeBody(w, r, &body); err == nil {
			err = repo.commit(r.Context(), body)
		}
	case "/api/connect", "/api/publish", "/api/push":
		var body remoteRequest
		if err = decodeBody(w, r, &body); err == nil {
			body.URL = strings.TrimSpace(body.URL)
			body.Name = strings.TrimSpace(body.Name)
			body.Username = strings.TrimSpace(body.Username)
			body.Token = strings.TrimSpace(body.Token)
			switch route {
			case "/api/connect":
				err = repo.connectOrigin(r.Context(), body.URL)
			case "/api/publish":
				err = repo.publish(r.Context(), a.github, body)
			case "/api/push":
				err = repo.pushOrigin(r.Context(), body.Branch, body.URL, body.Username, body.Token)
			}
		}
	default:
		fail(w, 404, errors.New("操作不存在"))
		return
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	if isMutation {
		result = struct {
			OK bool `json:"ok"`
		}{true}
	}
	_ = json.NewEncoder(w).Encode(result)
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any) error {
	reader := http.MaxBytesReader(w, r.Body, 256*1024)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("无法读取操作参数")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("操作参数包含多余内容")
	}
	return nil
}

func fail(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
