package httpapi

import (
	"mime"
	"net/http"
	"net/url"

	"ai-drama-studio-server/internal/tempassets"
	"github.com/gin-gonic/gin"
)

func registerTemporaryAssetRoutes(router *gin.Engine, store *tempassets.Store, path string) {
	if store == nil {
		return
	}
	read := func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.Header("X-Robots-Tag", "noindex, nofollow")
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		download := len(query["download"]) == 1 && query.Get("download") == "1" && path == tempassets.ResultPath
		if download {
			delete(query, "download")
		}
		if err != nil || len(query) != 2 || len(query["expires"]) != 1 || len(query["signature"]) != 1 {
			c.Status(http.StatusNotFound)
			return
		}
		f, m, err := store.Open(c.Param("id"), query.Get("expires"), query.Get("signature"))
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		defer f.Close()
		c.Header("Content-Type", m.MIME)
		disposition := "inline"
		if download {
			disposition = "attachment"
		}
		filename := m.ID
		if download {
			if ext := map[string]string{"video/mp4": ".mp4", "image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif"}[m.MIME]; ext != "" {
				filename += ext
			}
		}
		c.Header("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": filename}))
		http.ServeContent(c.Writer, c.Request, m.ID, m.CreatedAt, f)
	}
	// The URL signature authorizes only GET/HEAD of one input file.
	router.GET(path+":id", read)
	router.HEAD(path+":id", read)
}
