// wecom-preview sends one set of sample messages without connecting to a database.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/wecomnotify"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "--send" {
		fmt.Fprintln(os.Stderr, "Usage: provide the webhook on stdin and run with --send")
		os.Exit(2)
	}
	raw, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && len(raw) == 0 {
		fmt.Fprintln(os.Stderr, "webhook required")
		os.Exit(2)
	}
	s, err := wecomnotify.New(strings.TrimSpace(raw), true, slog.New(slog.NewTextHandler(os.Stderr, nil)), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid webhook")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := s.SendPreview(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Sent three sample messages and one chart.")
}
