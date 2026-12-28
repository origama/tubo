package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/origama/tubo/internal/accesslease"
)

func TestInviteStdinBoundsAndFraming(t *testing.T) {
	for _, suffix := range []string{"", "\n", "\r\n"} {
		marker := strings.Repeat("A", accesslease.MaxBytes)
		got, err := readInvite(strings.NewReader(marker + suffix))
		if err != nil || got != marker {
			t.Fatalf("valid frame ending %q rejected: %v", suffix, err)
		}
	}
	big := strings.NewReader(strings.Repeat("A", 2*accesslease.MaxBytes))
	if _, err := readInvite(big); err == nil || big.Len() < accesslease.MaxBytes-3 {
		t.Fatal("unbounded input or oversized invite accepted")
	}
}

type failingInviteInput struct{}

func (failingInviteInput) Read([]byte) (int, error) { return 0, errors.New("private-marker") }

func TestInviteStdinErrorsArePrivateAndSideEffectFree(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unopened")
	t.Setenv("TUBO_HOME", home)
	for _, input := range []io.Reader{nil, failingInviteInput{}, strings.NewReader(""), strings.NewReader("\n"), strings.NewReader(" private-marker"), strings.NewReader("private-marker\r"), strings.NewReader("private-marker\nsecond"), strings.NewReader("private-marker\n\n")} {
		var out bytes.Buffer
		app := App{In: input, Out: &out, Err: &out}
		err := app.Run(context.Background(), []string{"accept", "--token-stdin"})
		if err == nil || !strings.Contains(err.Error(), "invalid_input") || strings.Contains(err.Error(), "private-marker") || out.Len() != 0 {
			t.Fatal("bad stdin accepted or private data exposed")
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("invalid input created local state")
	}
}

func TestInviteStdinRejectsAmbiguousSources(t *testing.T) {
	for _, args := range [][]string{
		{"accept", "--token-stdin", "--token", "x"},
		{"accept", "--token-stdin", "--token="},
		{"connect", "--local", "127.0.0.1:1234", "--token-stdin", "--remote", "pip_x"},
		{"connect", "--local", "127.0.0.1:1234", "--token-stdin", "--token", "x"},
		{"revoke", "pipe-access", "--token-stdin"},
		{"revoke", "invite", "x", "--token-stdin"},
		{"accept", "--token-stdin", "--token-stdin"},
	} {
		if _, err := parseCommandForTest(t, args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestInviteStdinRevokeNeverFallsBackToScopedID(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unopened")
	t.Setenv("TUBO_HOME", home)
	app := App{In: strings.NewReader("jti_private-marker\n"), Out: io.Discard, Err: io.Discard}
	err := app.Run(context.Background(), []string{"revoke", "invite", "--token-stdin"})
	if err == nil || !strings.Contains(err.Error(), "invalid_input") || strings.Contains(err.Error(), "private-marker") {
		t.Fatal("expected private input error")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("invalid revocation touched state")
	}
}
