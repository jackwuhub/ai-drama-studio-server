package aicost

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstream"
)

const (
	maxVideoUploadBytes        = 24 << 20
	maxVideoMultipartBytes     = requestlimit.GenerationBytes
	maxVideoPartAttributeBytes = 256
	// Covers the boundary, fixed headers, and the escaped name and filename.
	maxVideoPartOverhead = 1536
)

// CreateVideoMultipartTracked submits video metadata and files in a single
// multipart POST. Payload must be a JSON object with string, number, boolean,
// or string array values. Arrays emit repeated parts under the exact field name; empty
// arrays are omitted. Files follow the text parts, in the supplied order.
// As with CreateVideoTracked, do not retry an unknown submission outcome.
func (c *Client) CreateVideoMultipartTracked(ctx context.Context, payload json.RawMessage, files []VideoUpload) (VideoResult, error) {
	if ctx == nil || !validVideoPayload(payload) || len(files) > MaxVideoMultipartParts {
		return VideoResult{}, ErrVideoInput
	}
	if err := ctx.Err(); err != nil {
		return VideoResult{}, err
	}
	totalFiles := 0
	for _, file := range files {
		if !validVideoPartAttribute(file.Field) || !validVideoPartAttribute(file.Filename) ||
			strings.ContainsAny(file.Filename, "/\\") || file.Filename == "." || file.Filename == ".." ||
			!validVideoPartAttribute(file.ContentType) || len(file.Data) == 0 || len(file.Data) > maxVideoUploadBytes-totalFiles {
			return VideoResult{}, ErrVideoInput
		}
		if mediaType, _, err := mime.ParseMediaType(file.ContentType); err != nil || !strings.Contains(mediaType, "/") {
			return VideoResult{}, ErrVideoInput
		}
		totalFiles += len(file.Data)
	}

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	parts := newMappedParts(ctx)
	if err := writeVideoFormFields(w, payload, MaxVideoMultipartParts-len(files), parts); err != nil {
		return VideoResult{}, err
	}
	if body.Len()+totalFiles > maxVideoMultipartBytes {
		return VideoResult{}, ErrVideoInput
	}
	body.Grow(totalFiles + len(files)*maxVideoPartOverhead + 128)
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return VideoResult{}, err
		}
		header := make(textproto.MIMEHeader, 2)
		name, ok := parts.field(file.Field, file.Field, true)
		if !ok {
			return VideoResult{}, ErrVideoInput
		}
		header.Set("Content-Disposition", `form-data; name="`+escapeVideoPartAttribute.Replace(name)+`"; filename="`+escapeVideoPartAttribute.Replace(file.Filename)+`"`)
		header.Set("Content-Type", file.ContentType)
		part, err := w.CreatePart(header)
		if err != nil {
			return VideoResult{}, ErrVideoInput
		}
		if _, err := part.Write(file.Data); err != nil {
			return VideoResult{}, ErrVideoInput
		}
	}
	if err := w.Close(); err != nil || body.Len() > maxVideoMultipartBytes {
		return VideoResult{}, ErrVideoInput
	}
	response, requestID, err := c.videoRequest(ctx, http.MethodPost, "/v1/videos", body.Bytes(), w.FormDataContentType(), true)
	return trackedVideoResultForMode(response, requestID, err, upstream.RequiresLedgerRequestID(ctx))
}

var escapeVideoPartAttribute = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func validVideoPartAttribute(s string) bool {
	return s != "" && len(s) <= maxVideoPartAttributeBytes && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func writeVideoFormFields(w *multipart.Writer, payload json.RawMessage, partsLeft int, parts mappedParts) error {
	// The caller has already checked that payload is a valid JSON object.
	d := json.NewDecoder(bytes.NewReader(payload))
	d.UseNumber()
	_, _ = d.Token() // opening brace
	seen := make(map[string]bool)
	writeField := func(name, value string) error {
		if partsLeft <= 0 || w.WriteField(name, value) != nil {
			return ErrVideoInput
		}
		partsLeft--
		return nil
	}
	for d.More() {
		field, err := d.Token()
		name, ok := field.(string)
		if err != nil || !ok || !validVideoPartAttribute(name) || seen[name] || len(seen) >= MaxVideoMultipartParts {
			return ErrVideoInput
		}
		seen[name] = true
		name, ok = parts.field(name, name, false)
		if !ok {
			return ErrVideoInput
		}
		value, err := d.Token()
		if err != nil {
			return ErrVideoInput
		}
		switch v := value.(type) {
		case string:
			if err := writeField(name, v); err != nil {
				return err
			}
		case json.Number:
			if err := writeField(name, v.String()); err != nil {
				return err
			}
		case bool:
			if err := writeField(name, strconv.FormatBool(v)); err != nil {
				return err
			}
		case json.Delim:
			if v != '[' {
				return ErrVideoInput
			}
			for d.More() {
				item, err := d.Token()
				text, ok := item.(string)
				if err != nil || !ok {
					return ErrVideoInput
				}
				if err := writeField(name, text); err != nil {
					return err
				}
			}
			if _, err := d.Token(); err != nil { // closing bracket
				return ErrVideoInput
			}
		default:
			return ErrVideoInput
		}
	}
	return nil
}
