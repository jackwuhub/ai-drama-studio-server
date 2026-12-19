package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
)

func main() {
	if len(os.Args) != 2 || !auth.ValidAccount(os.Args[1]) {
		fmt.Fprintln(os.Stderr, "usage: bootstrap-operator <account> (3-32 ASCII letters, digits or underscore)")
		os.Exit(2)
	}
	// Refuse non-terminal stdin to prevent secrets in pipes, shell history, or automation logs.
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		fmt.Fprintln(os.Stderr, "password must be typed on a trusted terminal")
		os.Exit(2)
	}
	password, err := readPassword(os.Stdin, os.Stderr, func(args ...string) ([]byte, error) {
		command := exec.Command("stty", args...)
		command.Stdin = os.Stdin
		return command.Output()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "unable to read password or restore terminal")
		os.Exit(2)
	}
	if !auth.ValidPassword(password) {
		fmt.Fprintln(os.Stderr, "password must be 12-128 Unicode characters without control characters")
		os.Exit(2)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database unavailable")
		os.Exit(1)
	}
	defer pool.Close()
	s, err := auth.New(pool, os.Getenv("APP_AUTH_SECRET"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "authentication configuration invalid")
		os.Exit(1)
	}
	if _, err = s.BootstrapOperator(ctx, os.Args[1], password); err != nil {
		fmt.Fprintln(os.Stderr, "bootstrap failed: account exists or database unavailable")
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "administrator initialized")
}

// readPassword restores the original terminal settings before returning, including
// on read failure. No caller may call os.Exit while terminal echo is disabled.
func readPassword(input io.Reader, output io.Writer, terminal func(...string) ([]byte, error)) (password string, err error) {
	previous, err := terminal("-g")
	if err != nil {
		return "", fmt.Errorf("inspect terminal: %w", err)
	}
	fmt.Fprint(output, "Initial administrator password: ")
	if _, err = terminal("-echo"); err != nil {
		// Even a failed command may have changed terminal settings.
		_, restoreErr := terminal(strings.TrimSpace(string(previous)))
		return "", errors.Join(fmt.Errorf("disable echo: %w", err), restoreErr)
	}
	defer func() {
		_, restoreErr := terminal(strings.TrimSpace(string(previous)))
		fmt.Fprintln(output)
		if restoreErr != nil {
			password = ""
			err = errors.Join(err, fmt.Errorf("restore terminal: %w", restoreErr))
		}
	}()
	password, err = bufio.NewReader(input).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r"), nil
}
