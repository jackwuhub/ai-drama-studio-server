package skills

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"ai-drama-studio-server/internal/media"
)

const (
	maxPreviewBytes    = 8 << 20
	maxPreviewSetBytes = 80 << 20
)

type WailsPreview struct {
	Data []byte
	MIME string
}

type WailsPreviews struct{ assets map[string]WailsPreview }

// LoadWailsPreviews reads a dedicated, reviewed asset folder at startup, never
// the original Skill root. Only the fixed catalog's PNG/JPEG names are probed.
func LoadWailsPreviews(dir string) (WailsPreviews, error) {
	if dir == "" {
		return WailsPreviews{}, nil
	}
	if !filepath.IsAbs(dir) {
		return WailsPreviews{}, errors.New("Skill preview directory must be absolute")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return WailsPreviews{}, errors.New("Skill preview directory unavailable")
	}
	defer root.Close()
	return loadWailsPreviews(root.FS())
}

func loadWailsPreviews(root fs.FS) (WailsPreviews, error) {
	out := WailsPreviews{assets: make(map[string]WailsPreview)}
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return WailsPreviews{}, errors.New("Skill preview directory unreadable")
	}
	allowed := map[string]bool{}
	for _, option := range wailsOptions() {
		if option.Kind != "video_profile" {
			allowed[option.ID] = true
		}
	}
	var total int
	for _, e := range entries {
		name := e.Name()
		ext := filepath.Ext(name)
		id := name[:len(name)-len(ext)]
		if !allowed[id] || (ext != ".png" && ext != ".jpg") {
			continue
		}
		if !e.Type().IsRegular() || out.Has(id) {
			return WailsPreviews{}, errors.New("invalid or duplicate Skill preview: " + id)
		}
		f, err := root.Open(name)
		if err != nil {
			return WailsPreviews{}, errors.New("Skill preview unreadable: " + id)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxPreviewBytes+1))
		f.Close()
		mime, valid := validPreview(data, ext)
		total += len(data)
		if err != nil || !valid || total > maxPreviewSetBytes {
			return WailsPreviews{}, errors.New("invalid or oversized Skill preview: " + id)
		}
		out.assets[id] = WailsPreview{Data: data, MIME: mime}
	}
	return out, nil
}

func validPreview(data []byte, ext string) (string, bool) {
	if len(data) > maxPreviewBytes {
		return "", false
	}
	mime, err := media.ValidateImage(data)
	return mime, err == nil && ((ext == ".png" && mime == "image/png") || (ext == ".jpg" && mime == "image/jpeg"))
}

func (s WailsPreviews) Has(id string) bool { _, ok := s.assets[id]; return ok }

func (s WailsPreviews) Get(id string) (WailsPreview, bool) {
	asset, ok := s.assets[id]
	return asset, ok
}

// StageWailsPreviews copies only known cover locations from a reviewed Wails
// root. It never copies prompt text, third-party mirrors, or preview videos.
// A new output directory prevents replacing a deployed set in place.
func StageWailsPreviews(sourceDir, outputDir string) (int, error) {
	if !filepath.IsAbs(sourceDir) || !filepath.IsAbs(outputDir) {
		return 0, errors.New("source and output directories must be absolute")
	}
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	staged := make(map[string][]byte)
	var total int
	for _, opt := range wailsOptions() {
		_, slug, _ := strings.Cut(opt.ID, ".")
		var source, ext string
		switch opt.Kind {
		case "art", "cinema":
			ext = ".jpg"
			source = path.Join("library", opt.Kind, slug, "images/reference.jpg")
		case "story":
			ext = ".png"
			source = path.Join("library/story", slug, "images/reference.png")
		case "era":
			ext = ".png"
			source = path.Join("library/era/images", slug+ext)
		default:
			continue
		}
		info, err := root.Lstat(source)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxPreviewBytes {
			return 0, errors.New("invalid cover: " + opt.ID)
		}
		f, err := root.Open(source)
		if err != nil {
			return 0, err
		}
		data, err := io.ReadAll(io.LimitReader(f, maxPreviewBytes+1))
		f.Close()
		_, valid := validPreview(data, ext)
		total += len(data)
		if err != nil || !valid || total > maxPreviewSetBytes {
			return 0, errors.New("invalid or oversized cover: " + opt.ID)
		}
		staged[opt.ID+ext] = data
	}
	if len(staged) == 0 {
		return 0, errors.New("no known preview images found")
	}
	if err := os.Mkdir(outputDir, 0750); err != nil {
		return 0, err
	}
	output, err := os.OpenRoot(outputDir)
	if err != nil {
		return 0, err
	}
	defer output.Close()
	for name, data := range staged {
		if err := output.WriteFile(name, data, 0640); err != nil {
			return 0, err
		}
	}
	return len(staged), nil
}
