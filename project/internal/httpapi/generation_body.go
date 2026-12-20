package httpapi

import (
	"errors"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/requestlimit"
	"github.com/gin-gonic/gin"
)

const generationBodyTooLarge = "AI generation request body exceeds 100 MiB."

func limitGenerationBody(c *gin.Context) (io.Reader, error) {
	if c.Request.ContentLength > requestlimit.GenerationBytes {
		return nil, &http.MaxBytesError{Limit: requestlimit.GenerationBytes}
	}
	return http.MaxBytesReader(c.Writer, c.Request.Body, requestlimit.GenerationBytes), nil
}

func readGenerationBody(c *gin.Context) ([]byte, error) {
	body, err := limitGenerationBody(c)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(body)
}

// Multipart parsing may turn a read error into a syntax error. Remember the
// underlying request limit so a streamed oversized form still returns 413.
type multipartGenerationBody struct {
	input io.Reader
	limit *http.MaxBytesError
}

func (r *multipartGenerationBody) Read(p []byte) (int, error) {
	n, err := r.input.Read(p)
	if err != nil && r.limit == nil {
		errors.As(err, &r.limit)
	}
	return n, err
}

func (r *multipartGenerationBody) preserveLimitError(err *error) {
	if r.limit != nil {
		*err = r.limit
	}
}
