// Package modeltestfixture provides server-owned synthetic test inputs.
package modeltestfixture

import (
	"bytes"
	_ "embed"
)

//go:embed video.mp4
var video []byte

// Video returns the synthetic MP4. Callers own the returned bytes.
func Video() []byte { return bytes.Clone(video) }
