package channelmap

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"testing"
)

func TestMultipartBodyMapsOnlyConfiguredFields(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("prompt", "hello"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("image", "source.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte{0, 1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Version: 1, Request: map[string]string{"prompt": "input"}}
	raw, contentType, err := cfg.MultipartBody(buf.Bytes(), writer.FormDataContentType())
	if err != nil {
		t.Fatal(err)
	}
	_, params, _ := mime.ParseMediaType(contentType)
	reader := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	form, err := reader.ReadForm(1024)
	if err != nil || form.Value["input"][0] != "hello" || len(form.File["image"]) != 1 {
		t.Fatalf("incorrect multipart mapping: %v", err)
	}
	file, err := form.File["image"][0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(data, []byte{0, 1, 2}) || form.File["image"][0].Filename != "source.png" {
		t.Fatal("file changed")
	}
}
