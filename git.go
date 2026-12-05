package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const gitLimit = 2 * 1024 * 1024

var (
	objectID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	volume   = regexp.MustCompile(`^/vol[0-9]+/`)
)

type repository struct {
	path string
	git  string
}

type gitOutput struct {
	// A named buffer keeps io.Copy from bypassing Write via Buffer.ReadFrom.
	buffer  bytes.Buffer
	cut     bool
	onLimit func()
}

func (output *gitOutput) Write(data []byte) (int, error) {
	room := gitLimit - output.buffer.Len()
	output.buffer.Write(data[:min(room, len(data))])
	if len(data) > room && !output.cut {
		output.cut = true
		if output.onLimit != nil {
			output.onLimit()
		}
	}
	return len(data), nil
}

func (repo repository) run(ctx context.Context, allowTruncation bool, args ...string) (string, bool, error) {
	return repo.runConfigured(ctx, allowTruncation, 20*time.Second, nil, args...)
}

func (repo repository) runConfigured(ctx context.Context, allowTruncation bool, timeout time.Duration, environment []string, args ...string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	options := []string{
		"--no-pager", "--literal-pathspecs", "-C", repo.path,
		"-c", "safe.directory=" + repo.path,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.quotePath=false",
		"-c", "color.ui=false",
		"-c", "core.sshCommand=false",
		"-c", "protocol.allow=never",
		"-c", "submodule.recurse=false",
		"-c", "maintenance.auto=false",
		"-c", "gc.auto=0",
	}
	command := exec.CommandContext(ctx, repo.git, append(options, args...)...)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GIT_") {
			command.Env = append(command.Env, item)
		}
	}
	command.Env = append(command.Env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	command.Env = append(command.Env, environment...)
	command.WaitDelay = time.Second
	var stdout, stderr gitOutput
	if allowTruncation {
		stdout.onLimit = cancel
	}
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if stdout.cut {
		if allowTruncation {
			return stdout.buffer.String(), true, nil
		}
		return "", false, errors.New("Git 输出超过 2 MiB 上限")
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("Git 操作超时或已取消: %w", ctx.Err())
		}
		message := strings.TrimSpace(stderr.buffer.String())
		if message == "" {
			message = err.Error()
		}
		return "", false, errors.New(strings.ToValidUTF8(message, "�"))
	}
	return stdout.buffer.String(), false, nil
}

func (repo repository) text(ctx context.Context, args ...string) (string, error) {
	value, _, err := repo.run(ctx, false, args...)
	return value, err
}

func openRepository(ctx context.Context, path, git string, nas bool, extraDirs []string) (repository, error) {
	if !filepath.IsAbs(path) {
		return repository{}, errors.New("请输入仓库的绝对路径")
	}
	absolute, err := filepath.EvalSymlinks(path)
	if err != nil {
		return repository{}, fmt.Errorf("无法打开该路径: %w", err)
	}
	if nas && !volume.MatchString(absolute) {
		return repository{}, errors.New("请输入飞牛存储卷上的仓库路径，例如 /vol1/项目/仓库")
	}
	if nas && !authorizedRepository(absolute, extraDirs) {
		return repository{}, errors.New("请在飞牛应用中心的 Git Workbench 设置中给仓库目录授予读写权限，然后重启应用")
	}
	gitDir, err := os.Lstat(filepath.Join(absolute, ".git"))
	if err != nil || !gitDir.IsDir() {
		return repository{}, errors.New("请选择包含 .git 目录的普通 Git 仓库根目录")
	}
	repo := repository{path: absolute, git: git}
	gitRoot, err := repo.text(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return repository{}, err
	}
	if strings.TrimSuffix(gitRoot, "\n") != absolute {
		return repository{}, errors.New("Git 工作目录与选定的仓库路径不一致")
	}
	return repo, nil
}

func configuredRepositoryDirs(extraDirs []string) []string {
	return append(filepath.SplitList(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS")), extraDirs...)
}

func resolveRepositoryGrant(granted string) (string, bool) {
	if !filepath.IsAbs(granted) {
		return "", false
	}
	canonical, err := filepath.EvalSymlinks(granted)
	return canonical, err == nil
}

func pathWithin(root, path string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func authorizedRepository(path string, extraDirs []string) bool {
	for _, granted := range configuredRepositoryDirs(extraDirs) {
		if root, ok := resolveRepositoryGrant(granted); ok && pathWithin(root, path) {
			return true
		}
	}
	return false
}

type change struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

func decodeChanges(output string) []change {
	changes := make([]change, 0)
	for _, entry := range strings.Split(output, "\x00") {
		if len(entry) >= 4 && utf8.ValidString(entry[3:]) {
			changes = append(changes, change{Path: entry[3:], Code: entry[:2]})
		}
	}
	return changes
}

func (repo repository) changes(ctx context.Context, paths ...string) ([]change, error) {
	args := []string{"status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all"}
	if len(paths) > 0 {
		args = append(append(args, "--"), paths...)
	}
	output, err := repo.text(ctx, args...)
	return decodeChanges(output), err
}

type repoState struct {
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Branch     string      `json:"branch"`
	Branches   []string    `json:"branches"`
	Changes    []change    `json:"changes"`
	HasCommit  bool        `json:"hasCommit"`
	InProgress bool        `json:"inProgress"`
	Remote     remoteState `json:"remote"`
}

func (repo repository) state(ctx context.Context) (repoState, error) {
	result := repoState{Name: filepath.Base(repo.path), Path: repo.path, Branches: []string{}}
	branches, err := repo.text(ctx, "for-each-ref", "--format=%(refname:lstrip=2)", "--sort=refname", "refs/heads/")
	if err != nil {
		return result, err
	}
	branch, _ := repo.text(ctx, "symbolic-ref", "--quiet", "HEAD")
	result.Branch = strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	head, _ := repo.text(ctx, "rev-parse", "--verify", "HEAD")
	result.HasCommit = objectID.MatchString(strings.TrimSpace(head))
	if result.Branch == "" && result.HasCommit {
		result.Branch = "HEAD " + head[:7]
	}
	for _, name := range strings.Split(strings.TrimSpace(branches), "\n") {
		if name != "" {
			result.Branches = append(result.Branches, name)
		}
	}
	if !result.HasCommit && result.Branch != "" {
		result.Branches = append(result.Branches, result.Branch)
	}
	result.InProgress = repo.inProgress()
	result.Remote = repo.origin(ctx)
	result.Changes, err = repo.changes(ctx)
	return result, err
}

func (repo repository) inProgress() bool {
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(repo.path, ".git", marker)); err == nil {
			return true
		}
	}
	return false
}

func (repo repository) switchBranch(ctx context.Context, name string) error {
	ref := "refs/heads/" + name
	current, _ := repo.text(ctx, "symbolic-ref", "--quiet", "HEAD")
	if strings.TrimSpace(current) == ref {
		return nil
	}
	if _, err := repo.text(ctx, "show-ref", "--verify", "--quiet", ref); err != nil {
		return errors.New("该本地分支已不存在，请刷新仓库")
	}
	if repo.inProgress() {
		return errors.New("请先在终端完成当前 Git 操作，再切换分支")
	}
	_, err := repo.text(ctx, "switch", "--no-guess", "--", name)
	return err
}

type revision struct {
	ID      string `json:"id"`
	Short   string `json:"short"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

func (repo repository) history(ctx context.Context, offset int) ([]revision, error) {
	result := []revision{}
	commit, _ := repo.text(ctx, "rev-parse", "--verify", "HEAD")
	if !objectID.MatchString(strings.TrimSpace(commit)) {
		return result, nil
	}
	output, err := repo.text(ctx, "log", "-z", "--format=%H%x00%h%x00%an%x00%aI%x00%s", "-n", "50", fmt.Sprintf("--skip=%d", offset), strings.TrimSpace(commit), "--")
	parts := strings.Split(output, "\x00")
	for i := 0; i+4 < len(parts); i += 5 {
		result = append(result, revision{parts[i], parts[i+1], parts[i+2], parts[i+3], parts[i+4]})
	}
	return result, err
}

func (repo repository) revisionDiff(ctx context.Context, id string, truncate bool, kind string, rest ...string) (string, bool, error) {
	if !objectID.MatchString(id) {
		return "", false, errors.New("无效的提交编号")
	}
	parents, err := repo.text(ctx, "rev-list", "--parents", "-n", "1", id, "--")
	if err != nil {
		return "", false, err
	}
	ancestors := strings.Fields(parents)
	if len(ancestors) == 0 {
		return "", false, errors.New("未找到该提交")
	}
	options := []string{"--no-ext-diff", "--no-textconv", "--no-renames"}
	if len(ancestors) > 1 {
		command := append([]string{"diff"}, options...)
		command = append(command, kind, ancestors[1], id)
		return repo.run(ctx, truncate, append(command, rest...)...)
	}
	command := append([]string{"diff-tree", "--root", "--no-commit-id", "-r"}, options...)
	command = append(command, kind, id)
	return repo.run(ctx, truncate, append(command, rest...)...)
}

func (repo repository) revisionFiles(ctx context.Context, id string) ([]change, error) {
	out, _, err := repo.revisionDiff(ctx, id, false, "--name-status", "-z", "--")
	if err != nil {
		return nil, err
	}
	result := []change{}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields) && fields[i] != ""; i += 2 {
		if utf8.ValidString(fields[i+1]) {
			result = append(result, change{Path: fields[i+1], Code: fields[i]})
		}
	}
	return result, nil
}

type revisionDetails struct {
	Files []change `json:"files"`
	Body  string   `json:"body"`
}

func (repo repository) revisionDetails(ctx context.Context, id string) (revisionDetails, error) {
	files, err := repo.revisionFiles(ctx, id)
	if err != nil {
		return revisionDetails{}, err
	}
	body, _, err := repo.run(ctx, true, "show", "-s", "--no-notes", "--format=%b", id, "--")
	return revisionDetails{Files: files, Body: strings.TrimSpace(body)}, err
}

func (repo repository) workingDiff(ctx context.Context, file string) (string, bool, error) {
	if !filepath.IsLocal(filepath.FromSlash(file)) || file == "." || file != path.Clean(file) {
		return "", false, errors.New("请选择仓库内的文件")
	}
	changes, err := repo.changes(ctx, file)
	if err != nil {
		return "", false, err
	}
	for _, item := range changes {
		if item.Path != file {
			continue
		}
		if item.Code == "??" {
			return repo.newFileDiff(ctx, file)
		}
		head, _ := repo.text(ctx, "rev-parse", "--verify", "HEAD")
		options := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--patch"}
		if objectID.MatchString(strings.TrimSpace(head)) {
			options = append(options, strings.TrimSpace(head))
		} else if item.Code[1] == 'D' {
			return "", false, nil
		} else {
			return repo.newFileDiff(ctx, file)
		}
		return repo.run(ctx, true, append(options, "--", file)...)
	}
	return "", false, errors.New("这个文件没有待提交的改动，请刷新仓库")
}

func (repo repository) newFileDiff(ctx context.Context, path string) (string, bool, error) {
	root, err := os.OpenRoot(repo.path)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(path)
		return "@@ 新建符号链接 @@\n+" + target, false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, errors.New("此文件类型无法显示文本 diff")
	}
	if info.Size() > gitLimit {
		return "", true, nil
	}
	// Git's no-index diff returns 1 when a difference exists. Using an empty
	// side here avoids staging the new file merely to show it in the preview.
	file, err := root.Open(path)
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, gitLimit+1))
	if err != nil {
		return "", false, err
	}
	if len(content) > gitLimit {
		return "", true, nil
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return "二进制文件", false, nil
	}
	if len(content) == 0 {
		return "", false, nil
	}
	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	return fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s", len(lines), strings.Join(lines, "\n+")), false, nil
}

type commitRequest struct {
	Paths   []string `json:"paths"`
	Summary string   `json:"summary"`
	Body    string   `json:"body"`
	Name    string   `json:"name"`
	Email   string   `json:"email"`
}

func (repo repository) commit(ctx context.Context, request commitRequest) error {
	if len(request.Paths) == 0 || len(request.Paths) > 500 {
		return errors.New("请选择 1 至 500 个要提交的文件")
	}
	request.Summary = strings.TrimSpace(request.Summary)
	if request.Summary == "" || strings.ContainsAny(request.Summary, "\r\n") {
		return errors.New("请输入一行提交标题")
	}
	if repo.inProgress() {
		return errors.New("请先在终端完成当前 Git 操作，再按文件提交")
	}
	changes, err := repo.changes(ctx)
	if err != nil {
		return err
	}
	available := make(map[string]string, len(changes))
	for _, item := range changes {
		available[item.Path] = item.Code
	}
	paths, untracked := []string{}, []string{}
	for _, path := range request.Paths {
		code, ok := available[path]
		if !ok {
			return fmt.Errorf("文件的改动状态已变化，请刷新后再提交: %s", path)
		}
		delete(available, path)
		paths = append(paths, path)
		if code == "??" {
			untracked = append(untracked, path)
		}
	}
	args := []string{}
	if request.Name != "" || request.Email != "" {
		if strings.TrimSpace(request.Name) == "" || !strings.Contains(request.Email, "@") ||
			strings.ContainsAny(request.Name+request.Email, "\r\n\x00<>") {
			return errors.New("请填写有效的提交者姓名和邮箱")
		}
		args = append(args, "-c", "user.name="+strings.TrimSpace(request.Name), "-c", "user.email="+strings.TrimSpace(request.Email))
	}
	headBefore, _ := repo.text(ctx, "rev-parse", "--verify", "HEAD")
	if len(untracked) > 0 {
		_, err = repo.text(ctx, append([]string{"add", "--intent-to-add", "--"}, untracked...)...)
		if err != nil {
			return err
		}
	}
	args = append(args, "commit", "--only", "--no-gpg-sign", "-m", request.Summary)
	if strings.TrimSpace(request.Body) != "" {
		args = append(args, "-m", request.Body)
	}
	_, err = repo.text(ctx, append(append(args, "--"), paths...)...)
	if err != nil && len(untracked) > 0 {
		if cleanup := repo.cleanIntentEntries(headBefore, untracked); cleanup != nil {
			return fmt.Errorf("%w\n清理未追踪文件的暂存状态失败: %v", err, cleanup)
		}
	}
	return err
}

func (repo repository) cleanIntentEntries(headBefore string, paths []string) error {
	ctx := context.Background()
	headAfter, _ := repo.text(ctx, "rev-parse", "--verify", "HEAD")
	if headBefore != headAfter {
		return nil
	}
	changes, err := repo.changes(ctx)
	if err != nil {
		return err
	}
	intent := make(map[string]bool)
	for _, item := range changes {
		if item.Code == " A" {
			intent[item.Path] = true
		}
	}
	cleanup := []string{"rm", "--cached", "--quiet", "--"}
	for _, path := range paths {
		if intent[path] {
			cleanup = append(cleanup, path)
		}
	}
	if len(cleanup) == 4 {
		return nil
	}
	_, err = repo.text(ctx, cleanup...)
	return err
}
