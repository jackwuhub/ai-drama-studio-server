package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadPasswordRestoresTerminal(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input       io.Reader
		failRestore bool
		wantError   bool
	}{
		{"success", strings.NewReader(" trailing spaces  \n"), false, false},
		{"read failure", strings.NewReader("incomplete"), false, true},
		{"restore failure", strings.NewReader("password\n"), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			run := func(args ...string) ([]byte, error) {
				calls = append(calls, strings.Join(args, " "))
				if args[0] == "saved-state" && tc.failRestore {
					return nil, errors.New("restore failed")
				}
				if args[0] == "-g" {
					return []byte("saved-state\n"), nil
				}
				return nil, nil
			}
			value, err := readPassword(tc.input, io.Discard, run)
			if (err != nil) != tc.wantError {
				t.Fatalf("error = %v", err)
			}
			if strings.Join(calls, ",") != "-g,-echo,saved-state" {
				t.Fatalf("terminal not restored: %v", calls)
			}
			if tc.wantError && value != "" {
				t.Fatalf("password returned after error: %q", value)
			}
			if !tc.wantError && value != " trailing spaces  " {
				t.Fatalf("password whitespace changed: %q", value)
			}
		})
	}
}

func TestReadPasswordAttemptsRestoreAfterEchoFailure(t *testing.T) {
	var calls []string
	_, err := readPassword(strings.NewReader("unused\n"), io.Discard, func(args ...string) ([]byte, error) {
		calls = append(calls, args[0])
		if args[0] == "-g" {
			return []byte("saved-state"), nil
		}
		if args[0] == "-echo" {
			return nil, errors.New("echo failed")
		}
		return nil, nil
	})
	if err == nil || strings.Join(calls, ",") != "-g,-echo,saved-state" {
		t.Fatalf("failed to recover terminal: %v %v", calls, err)
	}
}
