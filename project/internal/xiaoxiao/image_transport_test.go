package xiaoxiao

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
)

func TestImageTransportStage(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "canceled"},
		{&net.DNSError{Err: "lookup failed"}, "dns"},
		{&tls.CertificateVerificationError{}, "tls_certificate"},
		{context.DeadlineExceeded, "timeout"},
		{syscall.ECONNRESET, "connection_reset"},
		{io.EOF, "connection_closed"},
		{fmt.Errorf("other failure"), "connection"},
	} {
		if got := imageTransportStage(fmt.Errorf("wrapped: %w", tc.err)); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
