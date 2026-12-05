package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type directoryItem struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Repository bool   `json:"repository"`
}

type directoryListing struct {
	Path       string          `json:"path"`
	Parent     string          `json:"parent"`
	Repository bool            `json:"repository"`
	Entries    []directoryItem `json:"entries"`
}

func browseDirectories(ctx context.Context, selected string, nas bool, extraDirs []string) (directoryListing, error) {
	roots := directoryRoots(nas, extraDirs)
	listing := directoryListing{Entries: []directoryItem{}}
	if selected == "" {
		for _, path := range roots {
			root, err := os.OpenRoot(path)
			if err != nil {
				continue
			}
			item := directoryItem{Name: path, Path: path, Repository: hasGitDirectory(root, ".")}
			root.Close()
			listing.Entries = append(listing.Entries, item)
		}
		return listing, nil
	}
	if !filepath.IsAbs(selected) {
		return listing, errors.New("请选择一个绝对目录路径")
	}
	selected = filepath.Clean(selected)
	base, relative := matchingDirectoryRoot(selected, roots)
	if base == "" || strings.Contains("/"+filepath.ToSlash(relative)+"/", "/.git/") {
		return listing, errors.New("此路径不在应用可浏览的目录内")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return listing, fmt.Errorf("无法访问所选目录: %w", err)
	}
	defer root.Close()
	folder, err := root.OpenRoot(relative)
	if err != nil {
		return listing, errors.New("无法打开所选目录，请确认目录存在并已授予访问权限")
	}
	defer folder.Close()
	dir, err := folder.Open(".")
	if err != nil {
		return listing, fmt.Errorf("无法读取所选目录: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return listing, fmt.Errorf("无法列出所选目录: %w", err)
	}
	listing.Path = selected
	listing.Repository = hasGitDirectory(folder, ".")
	if relative != "." {
		listing.Parent = filepath.Dir(selected)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return directoryListing{}, err
		}
		name := entry.Name()
		if !entry.IsDir() || name == ".git" || !utf8.ValidString(name) {
			continue
		}
		listing.Entries = append(listing.Entries, directoryItem{
			Name: name, Path: filepath.Join(selected, name), Repository: hasGitDirectory(folder, name),
		})
	}
	sort.Slice(listing.Entries, func(i, j int) bool {
		left, right := listing.Entries[i], listing.Entries[j]
		if left.Repository != right.Repository {
			return left.Repository
		}
		return left.Name < right.Name
	})
	return listing, nil
}

func directoryRoots(nas bool, extraDirs []string) []string {
	if !nas {
		root := string(filepath.Separator)
		if home, err := os.UserHomeDir(); err == nil && home != root {
			if resolved, err := filepath.EvalSymlinks(home); err == nil && resolved != root {
				return []string{resolved, root}
			}
		}
		return []string{root}
	}
	unique := make(map[string]bool)
	roots := []string{}
	for _, grant := range configuredRepositoryDirs(extraDirs) {
		path, ok := resolveRepositoryGrant(grant)
		if !ok || !volume.MatchString(path+"/") || !utf8.ValidString(path) || unique[path] {
			continue
		}
		unique[path] = true
		roots = append(roots, path)
	}
	sort.Strings(roots)
	return roots
}

func matchingDirectoryRoot(path string, roots []string) (string, string) {
	var base string
	for _, candidate := range roots {
		if pathWithin(candidate, path) && len(candidate) > len(base) {
			base = candidate
		}
	}
	if base == "" {
		return "", ""
	}
	relative, err := filepath.Rel(base, path)
	if err != nil {
		return "", ""
	}
	return base, relative
}

func hasGitDirectory(root *os.Root, path string) bool {
	entry, err := root.Lstat(filepath.Join(path, ".git"))
	return err == nil && entry.IsDir()
}
