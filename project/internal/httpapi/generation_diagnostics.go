package httpapi

import (
	"log/slog"
	"mime"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/requestdiag"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/gin-gonic/gin"
)

// Log failures that happen before a job is created as well as dispatch errors.
// The request ID also appears in the HTTP response for client support reports.
func logRejectedGeneration(c *gin.Context, requestID, protocol string, body []byte, files []upstreammedia.VideoUpload) {
	if c.Writer.Status() < 400 {
		return
	}
	var uploads []map[string]any
	for _, file := range files[:min(len(files), 30)] {
		kind, _ := models.VideoMaterialSlot(file.Field)
		if kind == "" {
			continue
		}
		contentType, _, _ := mime.ParseMediaType(file.ContentType)
		switch contentType {
		case "image/png", "image/jpeg", "image/webp", "video/mp4", "audio/mpeg", "audio/wav", "audio/x-wav":
		default:
			contentType = "unknown"
		}
		uploads = append(uploads, map[string]any{"field": file.Field, "bytes": len(file.Data), "content_type": contentType})
	}
	// A multipart parse failure can occur before a body snapshot exists.
	// Record only the media type and declared size, never the boundary.
	contentType, _, _ := mime.ParseMediaType(c.Request.Header.Get("Content-Type"))
	slog.WarnContext(c.Request.Context(), "generation request rejected",
		"request_id", requestID, "job_id", c.Writer.Header().Get("X-Generation-Job-Id"),
		"route", safeRoute(c), "protocol", protocol, "status", c.Writer.Status(), "code", c.GetString("generation_error_code"),
		"request", requestdiag.Snapshot(body), "uploads", uploads,
		"content_type", contentType, "content_length", c.Request.ContentLength)
}
