package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/skills"
)

const maxManualBytes = skills.MaxManualBytes

type importFunc func(context.Context, fs.FS, string) (int64, error)

var sourceRevisionPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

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
	replace := flags.Bool("replace-builtin", false, "replace the Wails builtin library atomically")
	backupPath := flags.String("backup", "", "new absolute path for the private builtin backup")
	sourceRevision := flags.String("source-revision", "", "Wails source Git commit for the import receipt")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: import-skills --root ABSOLUTE_PATH [--core-library-only] [--source-revision GIT_COMMIT] [--database-url POSTGRES_URL] [--dry-run] [--replace-builtin --backup ABSOLUTE_NEW_FILE]")
	}
	if *sourceRevision != "" && !sourceRevisionPattern.MatchString(*sourceRevision) {
		return errors.New("--source-revision must be a hexadecimal Git commit")
	}
	if (*replace && (!*firstParty || !filepath.IsAbs(*backupPath) || *dryRun)) || (!*replace && *backupPath != "") {
		return errors.New("--replace-builtin requires --core-library-only and a new absolute --backup path, without --dry-run")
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
	var manuals map[string]string
	if *replace || *sourceRevision != "" {
		manuals, err = replacementSource(root, keys)
		if err != nil {
			return err
		}
	}
	if *dryRun {
		fmt.Fprintf(output, "已验证 %d 个内置手册（dry-run，未连接数据库）\n", len(keys))
		if *sourceRevision != "" {
			printSourceReceipt(output, *sourceRevision, manuals)
		}
		return nil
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
	if *replace {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result, err := skills.ReplaceWailsBuiltins(ctx, pool, manuals, func(previous []skills.Manual) error {
			return writeBackup(*backupPath, previous)
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(output, "已替换为 %d 个内置手册：新增 %d、更新 %d、未变 %d、退役 %d；保留运营覆盖 %d 个（与新版同路径 %d 个）\n",
			len(manuals), result.Added, result.Updated, int64(len(manuals))-result.Added-result.Updated, result.Retired, result.Overrides, result.Shadowed)
		if *sourceRevision != "" {
			printSourceReceipt(output, *sourceRevision, manuals)
		}
		return nil
	}
	store := skills.NewManualStore(pool)
	if err := importAll(context.Background(), root, keys, store.ImportBuiltin, output); err != nil {
		return err
	}
	if *sourceRevision != "" {
		printSourceReceipt(output, *sourceRevision, manuals)
	}
	return nil
}

func printSourceReceipt(output io.Writer, revision string, manuals map[string]string) {
	paths := make([]string, 0, len(manuals))
	for path := range manuals {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	hash := sha256.New()
	for _, path := range paths {
		fmt.Fprintf(hash, "%s\x00%x\n", path, sha256.Sum256([]byte(manuals[path])))
	}
	fmt.Fprintf(output, "Wails 来源 %s · 手册集 SHA-256 %x\n", revision, hash.Sum(nil))
}

func replacementSource(root fs.FS, keys []string) (map[string]string, error) {
	manuals := make(map[string]string, len(keys))
	for _, name := range keys {
		key := skills.CanonicalManualKey(name)
		if _, exists := manuals[key]; exists {
			return nil, fmt.Errorf("重复手册键: %s", key)
		}
		f, err := root.Open(name)
		if err != nil {
			return nil, fmt.Errorf("打开手册失败: %s", name)
		}
		body, err := io.ReadAll(io.LimitReader(f, maxManualBytes+1))
		closeErr := f.Close()
		if err != nil || closeErr != nil || len(body) > maxManualBytes {
			return nil, fmt.Errorf("读取手册失败: %s", name)
		}
		manuals[key] = string(body)
	}
	return manuals, nil
}

func writeBackup(name string, previous []skills.Manual) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("无法创建专用备份文件（必须是新文件）")
	}
	writeErr := json.NewEncoder(f).Encode(previous)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("备份未能完整保存，未替换手册")
	}
	return nil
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
