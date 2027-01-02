package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, extra string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, kind := range []string{"image", "video"} {
		for _, name := range []string{"main.py", "info.json", "ui/index.html", "yuchuang_typetale_bridge.py"} {
			f, e := z.Create(kind + "_plugins/yuchuang_" + kind + "/" + name)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = f.Write([]byte("new")); e != nil {
				t.Fatal(e)
			}
		}
	}
	if extra != "" {
		f, e := z.Create(extra)
		if e != nil {
			t.Fatal(e)
		}
		f.Write([]byte("bad"))
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestInstallPreservesConfigAndBacksUp(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "_internal"), 0755)
	os.WriteFile(filepath.Join(root, "字字动画.exe"), []byte("host"), 0644)
	old := filepath.Join(root, "_internal", "plugins", "image_plugins", "yuchuang_image")
	os.MkdirAll(old, 0755)
	os.WriteFile(filepath.Join(old, "config.json"), []byte("secret"), 0600)
	if e := install(root, fixture(t, "")); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(filepath.Join(old, "config.json"))
	if e != nil || string(data) != "secret" {
		t.Fatal("config lost", e)
	}
	backups, _ := filepath.Glob(filepath.Join(root, ".yuchuang-plugin-backup", "*", "image_plugins", "yuchuang_image", "config.json"))
	if len(backups) != 1 {
		t.Fatal("backup missing")
	}
	if _, e = os.Stat(filepath.Join(root, "_internal", "plugins", "video_plugins", "yuchuang_video", "main.py")); e != nil {
		t.Fatal(e)
	}
}
func TestRejectTraversalBeforeChanges(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "_internal"), 0755)
	os.WriteFile(filepath.Join(root, "字字动画.exe"), []byte("host"), 0644)
	if install(root, fixture(t, "image_plugins/yuchuang_image/../../escape")) == nil {
		t.Fatal("accepted traversal")
	}
	if _, e := os.Stat(filepath.Join(root, "_internal", "plugins")); !os.IsNotExist(e) {
		t.Fatal("unexpected installation")
	}
}
