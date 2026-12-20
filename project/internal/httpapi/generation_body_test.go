package httpapi

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

type zeroGenerationReader struct{}

func (zeroGenerationReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestGenerationBodyLimitBoundary(t *testing.T) {
	const max = 100 << 20
	for _, tc := range []struct {
		name     string
		size     int64
		declared int64
		wantRead int64
	}{
		{"exact limit", max, -1, max},
		{"chunked overflow", max + 1, -1, max},
		{"declared overflow", 0, max + 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/generations", io.LimitReader(zeroGenerationReader{}, tc.size))
			c.Request.ContentLength = tc.declared
			body, err := limitGenerationBody(c)
			var n int64
			if err == nil {
				n, err = io.Copy(io.Discard, body)
			}
			var limit *http.MaxBytesError
			wantError := tc.size > max || tc.declared > max
			if n != tc.wantRead || (wantError && (!errors.As(err, &limit) || limit.Limit != max)) || (!wantError && err != nil) {
				t.Fatalf("read %d bytes, error %v", n, err)
			}
		})
	}
}
