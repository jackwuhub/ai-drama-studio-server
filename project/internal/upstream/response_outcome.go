package upstream

import "io"

// MarkIncompleteResponse lets a protocol reader report an invalid or
// incomplete response to an optional transport observer.
func MarkIncompleteResponse(body io.ReadCloser) {
	if observer, ok := body.(interface{ MarkIncompleteResponse() }); ok {
		observer.MarkIncompleteResponse()
	}
}
