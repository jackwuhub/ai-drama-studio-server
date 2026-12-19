package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/skills"
)

const maxManualBytes = skills.MaxManualBytes

type importFunc func(context.Context, fs.FS, string) (int64, error)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("import-skills", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rootPath := flags.String("root", "", "absolute Wails engine/skills directory")
	databaseURL := flags.String("database-url", os.Getenv("DATABASE_URL"), "PostgreSQL connection URL (defaults to DATABASE_URL)")
	dryRun := flags.Bool("dry-run", false, "validate without connecting to the database")
	firstParty := flags.Bool("core-library-only", false, "skip the h3 and modelscope reference mirrors")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: import-skills --root ABSOLUTE_PATH [--core-library-only] [--database-url POSTGRES_URL] [--dry-run]")
	}
	if !filepath.IsAbs(*rootPath) {
		return errors.New("--root must be an absolute directory")
	}
	source, err := os.OpenRoot(*rootPath)
	if err != nil {
		return errors.New("--root must be an existing directory")
	}
	defer source.Close()
	root := source.FS()
	keys, err := enumerateScope(root, *firstParty)
	if err != nil {
		return err
	}
	if *dryRun {
		fmt.Fprintf(output, "已验证 %d 个内置手册（dry-run，未连接数据库）\n", len(keys))
		return nil
	}
	if *databaseURL == "" {
		return errors.New("--database-url is required unless --dry-run")
	}
	cfg, err := config.Load(func(key string) string {
		if key == "DATABASE_URL" {
			return *databaseURL
		}
		return os.Getenv(key)
	})
	if err != nil {
		return fmt.Errorf("数据库配置无效: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.DatabaseTimeout)
	pool, err := database.Open(ctx, cfg)
	cancel()
	if err != nil {
		return errors.New("数据库连接失败（详情已隐藏）")
	}
	defer pool.Close()
	store := skills.NewManualStore(pool)
	return importAll(context.Background(), root, keys, store.ImportBuiltin, output)
}

func enumerate(root fs.FS) ([]string, error) {
	return enumerateScope(root, false)
}

func enumerateScope(root fs.FS, coreLibraryOnly bool) ([]string, error) {
	var keys []string
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("枚举手册失败: %w", walkErr)
		}
		if entry.IsDir() {
			switch path.Base(name) {
			case "images", "node_modules", ".git", "dist":
				return fs.SkipDir
			}
			if name != "." && !strings.Contains(name, "/") {
				switch name {
				case "core", "library", "vprompt":
				case "h3", "modelscope":
					if coreLibraryOnly {
						return fs.SkipDir
					}
				default:
					return fs.SkipDir
				}
			}
			return nil
		}
		if !skills.ValidManualSourcePath(name) {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("手册不是普通文件: %s", name)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("检查手册失败 %s: %w", name, err)
		}
		if info.Size() > maxManualBytes {
			return fmt.Errorf("手册超过大小限制: %s", name)
		}
		file, err := root.Open(name)
		if err != nil {
			return fmt.Errorf("读取手册失败 %s: %w", name, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(file, maxManualBytes+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			return fmt.Errorf("读取手册失败: %s", name)
		}
		if len(body) > maxManualBytes || !utf8.Valid(body) || strings.ContainsRune(string(body), 0) || strings.TrimSpace(string(body)) == "" {
			return fmt.Errorf("手册内容无效: %s", name)
		}
		keys = append(keys, name)
		return nil
	})
	return keys, err
}

func importAll(ctx context.Context, root fs.FS, keys []string, importBuiltin importFunc, output io.Writer) error {
	for _, key := range keys {
		if _, err := importBuiltin(ctx, root, key); err != nil {
			return fmt.Errorf("导入手册失败 %s（数据库详情已隐藏）", key)
		}
	}
	fmt.Fprintf(output, "已导入 %d 个内置手册\n", len(keys))
	return nil
}
