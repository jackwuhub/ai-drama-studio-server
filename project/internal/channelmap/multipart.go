package channelmap

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
)

// MultipartBody applies the same top-level field renames as RequestBody,
// retaining file contents and part headers.
func (c Config) MultipartBody(raw []byte, contentType string) ([]byte, string, error) {
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || kind != "multipart/form-data" || params["boundary"] == "" {
		return nil, "", ErrMapping
	}
	reader := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.SetBoundary(params["boundary"]); err != nil {
		return nil, "", ErrMapping
	}
	names := make(map[string]string)
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", ErrMapping
		}
		disposition, attrs, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil || disposition != "form-data" || attrs["name"] == "" {
			return nil, "", ErrMapping
		}
		name := attrs["name"]
		target := name
		if mapped, ok := c.Request[name]; ok {
			target = mapped
		}
		if previous, ok := names[target]; ok && previous != name {
			return nil, "", ErrMapping
		}
		names[target] = name
		attrs["name"] = target
		part.Header.Set("Content-Disposition", mime.FormatMediaType(disposition, attrs))
		dst, err := writer.CreatePart(part.Header)
		if err != nil {
			return nil, "", ErrMapping
		}
		if _, err := io.Copy(dst, part); err != nil {
			return nil, "", ErrMapping
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", ErrMapping
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}
