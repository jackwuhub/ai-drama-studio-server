package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealWailsRootDryRunAndImportBoundary(t *testing.T) {
	rootPath, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rootPath); err != nil {
		t.Skip("真实 Wails skills root 不存在")
	}
	root := os.DirFS(rootPath)
	keys, err := enumerate(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		t.Fatal("未发现任何允许的手册")
	}
	seen := make(map[string]bool)
	for _, key := range keys {
		if seen[key] || strings.HasPrefix(key, "stage/") {
			t.Fatalf("越界或重复手册: %s", key)
		}
		seen[key] = true
	}
	if !seen["core/00_project_contract.md"] {
		t.Fatal("未枚举真实 core 手册")
	}
	for _, category := range []string{"library", "vprompt"} {
		found := false
		for _, key := range keys {
			if strings.HasPrefix(key, category+"/") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("未枚举 %s 手册", category)
		}
	}
	var output bytes.Buffer
	if err := run([]string{"--root", rootPath, "--dry-run"}, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "dry-run") || !strings.Contains(output.String(), "个内置手册") {
		t.Fatalf("dry-run 输出异常: %s", output.String())
	}
	var imported []string
	output.Reset()
	err = importAll(context.Background(), root, keys, func(_ context.Context, fsys fs.FS, key string) (int64, error) {
		body, err := fs.ReadFile(fsys, key)
		if err != nil || len(body) == 0 {
			t.Fatalf("无法从真实 root 读取 %s: %v", key, err)
		}
		imported = append(imported, key)
		return 1, nil
	}, &output)
	if err != nil || len(imported) != len(keys) || !strings.Contains(output.String(), "已导入") {
		t.Fatalf("导入边界异常: %v, %d/%d", err, len(imported), len(keys))
	}
}

func TestReplaceRequiresCuratedScopeAndBackup(t *testing.T) {
	root, backup := t.TempDir(), filepath.Join(t.TempDir(), "manuals.json")
	for _, args := range [][]string{
		{"--replace-builtin", "--backup", backup},
		{"--replace-builtin", "--core-library-only"},
		{"--replace-builtin", "--core-library-only", "--backup", backup, "--dry-run"},
		{"--backup", backup},
	} {
		if err := run(append([]string{"--root", root}, args...), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--replace-builtin requires") {
			t.Fatalf("expected replacement flag validation, got %v", err)
		}
	}
	if err := writeBackup(backup, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(backup); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("backup must be private: %v %v", info, err)
	}
	if err := writeBackup(backup, nil); err == nil {
		t.Fatal("existing backup overwritten")
	}
}

func TestEnumerateValidatesAllBeforeImport(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootPath, "core"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "core", "00_project_contract.md"), []byte("valid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootPath, "stage"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "stage", "outline.md"), []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "core", "05_agent_orchestrator.md"), []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := enumerate(os.DirFS(rootPath)); err == nil {
		t.Fatal("必须在任何导入之前拒绝无效 UTF-8")
	}
	if err := os.WriteFile(filepath.Join(rootPath, "core", "05_agent_orchestrator.md"), []byte("valid"), 0600); err != nil {
		t.Fatal(err)
	}
	keys, err := enumerate(os.DirFS(rootPath))
	if err != nil || len(keys) != 2 {
		t.Fatalf("应仅导入两个内置手册: %v %v", keys, err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "core", "05_agent_orchestrator.md"), bytes.Repeat([]byte("a"), maxManualBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := enumerate(os.DirFS(rootPath)); err == nil {
		t.Fatal("必须拒绝超大手册")
	}
}

func TestRunRequiresExplicitRootAndDatabase(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"--root", t.TempDir()}, &output); err == nil {
		t.Fatal("必须显式提供数据库连接")
	}
	if err := run([]string{"--dry-run"}, &output); err == nil {
		t.Fatal("必须显式提供 root")
	}
}
