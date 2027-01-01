package httpapi

import (
	"errors"
	"log/slog"
	"mime"
	"regexp"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/requestdiag"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/gin-gonic/gin"
)

var diagnosticChoice = regexp.MustCompile(`^(?:[0-9]{1,4}(?:[:x][0-9]{1,4})?(?:[pPkK])?|auto|low|medium|high|standard|hd|true|false)$`)

func videoDiagnosticField(field string) string {
	switch field {
	case "count":
		return "seconds"
	case "seconds", "duration", "resolution", "aspect_ratio", "size", "quality", "audio", "prompt", "model", "reference_mode":
		return field
	}
	if kind, _ := models.VideoMaterialSlot(field); kind != "" {
		return field
	}
	return ""
}

// Store only bounded, public validation metadata. Error strings and request
// content can contain prompts, signed URLs or credentials.
func recordVideoRejection(c *gin.Context, err error) {
	var rejection *generation.VideoRejection
	var parameter *pricing.ParameterError
	detail := gin.H{"stage": "http_validation", "reason": "invalid_input"}
	if errors.As(err, &rejection) {
		detail["stage"], detail["reason"] = rejection.Stage, rejection.Reason
		if field := videoDiagnosticField(rejection.Field); field != "" {
			detail["field"] = field
		}
	}
	if errors.As(err, &parameter) {
		detail["reason"] = "parameter_validation"
		if field := videoDiagnosticField(parameter.Field); field != "" {
			detail["field"] = field
			if parameter.Minimum != 0 {
				detail["minimum"] = parameter.Minimum
			}
			if parameter.Maximum != 0 {
				detail["maximum"] = parameter.Maximum
			}
			var choices []string
			for _, choice := range parameter.Options[:min(len(parameter.Options), 32)] {
				if diagnosticChoice.MatchString(choice) {
					choices = append(choices, choice)
				}
			}
			if len(choices) > 0 {
				detail["options"] = choices
			}
		}
	}
	c.Set("video_rejection", detail)
}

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
	attrs := []any{
		"request_id", requestID, "job_id", c.Writer.Header().Get("X-Generation-Job-Id"),
		"route", safeRoute(c), "protocol", protocol, "status", c.Writer.Status(), "code", c.GetString("generation_error_code"),
		"request", requestdiag.Snapshot(body), "uploads", uploads,
		"content_type", contentType, "content_length", c.Request.ContentLength}
	if protocol == string(generation.RawVideo) && c.Writer.Status() == 422 {
		if detail, ok := c.Get("video_rejection"); ok {
			attrs = append(attrs, "rejection", detail)
		} else {
			attrs = append(attrs, "rejection", gin.H{"stage": "http_validation", "reason": "invalid_input"})
		}
	}
	slog.WarnContext(c.Request.Context(), "generation request rejected", attrs...)
}
