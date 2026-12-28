package cli

import (
	"bytes"
	"errors"
	"io"
	"os"

	"github.com/origama/tubo/internal/accesslease"
)

// readInvite accepts one bounded base64url field with an optional final LF or
// CRLF. Read through EOF so a second credential is never silently ignored.
// Decoding and authorization remain the responsibility of the existing path.
func readInvite(in io.Reader) (string, error) {
	if in == nil {
		return "", errors.New("invalid_input: missing invite input")
	}
	if file, ok := in.(*os.File); ok {
		if info, err := file.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return "", errors.New("invalid_input: pipe the invite to --token-stdin or redirect a file; do not paste into an echoing terminal")
		}
	}
	invalid := errors.New("invalid_input: expected a single exact invite on stdin")
	data, err := io.ReadAll(io.LimitReader(in, accesslease.MaxBytes+3))
	if err != nil {
		return "", invalid
	}
	if bytes.HasSuffix(data, []byte("\n")) {
		data = bytes.TrimSuffix(data[:len(data)-1], []byte("\r"))
	}
	if len(data) == 0 || len(data) > accesslease.MaxBytes || bytes.IndexAny(data, " \t\r\n\x00") >= 0 {
		return "", invalid
	}
	return string(data), nil
}
