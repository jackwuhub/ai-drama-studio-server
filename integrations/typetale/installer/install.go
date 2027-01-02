package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func validHost(root string) bool {
	for _, name := range []string{"字字动画.exe", "TypeTale.exe", "ZiziGenerator.exe"} {
		st, err := os.Stat(filepath.Join(root, name))
		if err == nil && !st.IsDir() {
			st, err = os.Stat(filepath.Join(root, "_internal"))
			return err == nil && st.IsDir()
		}
	}
	return false
}

func install(root string, payload []byte) error {
	if !validHost(root) {
		return fmt.Errorf("未识别字字动画目录")
	}
	archive, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(root, ".yuchuang-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	allowed := map[string]bool{"image_plugins/yuchuang_image/": true, "video_plugins/yuchuang_video/": true}
	seen := map[string]bool{}
	for _, f := range archive.File {
		name := f.Name
		if strings.Contains(name, "\\") || strings.Contains(name, ":") || strings.Contains(name, "..") {
			return fmt.Errorf("安装包路径无效")
		}
		ok := false
		for prefix := range allowed {
			if strings.HasPrefix(name, prefix) {
				ok = true
				seen[prefix] = true
				break
			}
		}
		if !ok || f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("安装包包含未知文件")
		}
		dest := filepath.Join(stage, filepath.FromSlash(name))
		if f.FileInfo().IsDir() {
			if err = os.MkdirAll(dest, 0755); err != nil {
				return err
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		src, e := f.Open()
		if e != nil {
			return e
		}
		out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			src.Close()
			return e
		}
		_, e = io.Copy(out, src)
		closeErr := out.Close()
		src.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if len(seen) != 2 {
		return fmt.Errorf("安装包不完整")
	}
	types := []string{"image_plugins/yuchuang_image", "video_plugins/yuchuang_video"}
	for _, rel := range types {
		for _, file := range []string{"main.py", "info.json", "ui/index.html", "yuchuang_typetale_bridge.py"} {
			if st, e := os.Stat(filepath.Join(stage, filepath.FromSlash(rel), filepath.FromSlash(file))); e != nil || st.IsDir() {
				return fmt.Errorf("安装包缺少 %s", file)
			}
		}
	}
	backup := filepath.Join(root, ".yuchuang-plugin-backup", time.Now().UTC().Format("20060102T150405.000000000Z"))
	type change struct {
		dest, old string
		installed bool
	}
	changes := []change{}
	rollback := func() {
		for i := len(changes) - 1; i >= 0; i-- {
			c := changes[i]
			if c.installed {
				os.RemoveAll(c.dest)
			}
			if c.old != "" {
				os.Rename(c.old, c.dest)
			}
		}
	}
	for _, rel := range types {
		dest := filepath.Join(root, "_internal", "plugins", filepath.FromSlash(rel))
		if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			rollback()
			return err
		}
		c := change{dest: dest}
		if _, e := os.Lstat(dest); e == nil {
			old := filepath.Join(backup, filepath.FromSlash(rel))
			if err = os.MkdirAll(filepath.Dir(old), 0755); err != nil {
				rollback()
				return err
			}
			config := filepath.Join(dest, "config.json")
			if data, e := os.ReadFile(config); e == nil {
				if err = os.WriteFile(filepath.Join(stage, filepath.FromSlash(rel), "config.json"), data, 0600); err != nil {
					rollback()
					return err
				}
			}
			if err = os.Rename(dest, old); err != nil {
				rollback()
				return err
			}
			c.old = old
		} else if !os.IsNotExist(e) {
			rollback()
			return e
		}
		changes = append(changes, c)
		if err = os.Rename(filepath.Join(stage, filepath.FromSlash(rel)), dest); err != nil {
			rollback()
			return err
		}
		changes[len(changes)-1].installed = true
	}
	return nil
}
