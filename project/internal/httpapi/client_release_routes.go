package httpapi

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"ai-drama-studio-server/internal/clientreleases"
	"github.com/gin-gonic/gin"
)

func serveClientRelease(c *gin.Context, release clientreleases.Release, file *os.File) {
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": release.Filename}))
	c.Header("Content-Type", "application/octet-stream")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, no-store")
	c.Header("ETag", `"sha256-`+release.SHA256+`"`)
	http.ServeContent(c.Writer, c.Request, release.Filename, release.CreatedAt, file)
}

func clientReleaseError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, clientreleases.ErrVersionNotHigher):
		authError(c, 400, "CLIENT_RELEASE_VERSION_NOT_HIGHER", "版本号必须高于当前线上版本")
	case errors.Is(err, clientreleases.ErrInvalid):
		authError(c, 400, "INVALID_CLIENT_RELEASE", "版本、架构或文件格式无效")
	case errors.Is(err, clientreleases.ErrNotFound):
		authError(c, 404, "CLIENT_RELEASE_NOT_FOUND", "客户端版本不存在")
	default:
		authError(c, 503, "CLIENT_RELEASE_UNAVAILABLE", "客户端版本服务暂不可用")
	}
}

func registerClientReleasePublic(r *gin.Engine, s *clientreleases.Service, origin string) {
	if s == nil {
		return
	}
	group := r.Group("/api/v1/public/client-releases")
	type publicRelease struct {
		clientreleases.Release
		DownloadURL string `json:"download_url"`
	}
	public := func(row clientreleases.Release) publicRelease {
		return publicRelease{row, origin + "/api/v1/public/client-releases/" + url.PathEscape(row.ID) + "/download"}
	}
	group.GET("", func(c *gin.Context) {
		rows, err := s.Repo.List(c.Request.Context(), true)
		if err != nil {
			clientReleaseError(c, err)
			return
		}
		items := make([]publicRelease, 0, len(rows))
		for _, row := range rows {
			items = append(items, public(row))
		}
		c.Header("Cache-Control", "no-cache")
		c.JSON(200, gin.H{"items": items})
	})
	group.GET("/current", func(c *gin.Context) {
		row, err := s.Repo.Current(c.Request.Context(), c.Query("platform"), c.Query("architecture"))
		if err != nil {
			clientReleaseError(c, err)
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.JSON(200, public(row))
	})
	group.GET("/:id/download", func(c *gin.Context) {
		release, file, err := s.File(c.Request.Context(), c.Param("id"))
		if err != nil {
			clientReleaseError(c, err)
			return
		}
		defer file.Close()
		serveClientRelease(c, release, file)
	})
}

func registerClientReleaseAdmin(admin *gin.RouterGroup, s *clientreleases.Service) {
	if s == nil {
		return
	}
	group := admin.Group("/client-releases")
	group.GET("", func(c *gin.Context) {
		rows, err := s.Repo.List(c.Request.Context(), false)
		if err != nil {
			clientReleaseError(c, err)
			return
		}
		next := map[string]string{}
		for _, arch := range []string{"amd64", "arm64"} {
			current := ""
			for _, row := range rows {
				if row.Architecture == arch {
					current = row.Version
				}
			}
			next[arch], err = clientreleases.NextVersion(current)
			if err != nil {
				clientReleaseError(c, err)
				return
			}
		}
		c.JSON(200, gin.H{"items": rows, "next_versions": next})
	})
	group.POST("", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, clientreleases.MaxBytes+(1<<20))
		if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
			clientReleaseError(c, clientreleases.ErrInvalid)
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			clientReleaseError(c, clientreleases.ErrInvalid)
			return
		}
		defer file.Close()
		if filepath.Base(header.Filename) != header.Filename {
			clientReleaseError(c, clientreleases.ErrInvalid)
			return
		}
		row, err := s.Upload(c.Request.Context(), strings.TrimSpace(c.PostForm("version")), c.PostForm("architecture"), header.Filename, c.PostForm("notes"), file)
		if err != nil {
			clientReleaseError(c, err)
			return
		}
		c.JSON(201, row)
	})
	group.DELETE("/:id", func(c *gin.Context) {
		if err := s.Delete(c.Request.Context(), c.Param("id")); err != nil {
			clientReleaseError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}
