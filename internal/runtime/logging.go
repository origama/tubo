package runtime

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Logger receives runtime diagnostics. Embedders inject one through
// WithLogger; the CLI injects nothing and keeps the environment-driven stderr
// behavior. No package-global logger exists: the logger travels with the
// context that owns the runtime.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

type loggerKey struct{}

// WithLogger returns a context whose runtime diagnostics go to l. A nil l
// silences diagnostics.
func WithLogger(ctx context.Context, l Logger) context.Context {
	if l == nil {
		l = discardLogger{}
	}
	return context.WithValue(ctx, loggerKey{}, l)
}

type discardLogger struct{}

func (discardLogger) Infof(string, ...any) {}
func (discardLogger) Warnf(string, ...any) {}

// envLogger preserves the CLI behavior: stderr, gated by TUBO_* variables.
type envLogger struct{}

func (envLogger) Infof(format string, args ...any) {
	if os.Getenv("TUBO_QUIET") == "1" {
		return
	}
	verbosity, _ := strconv.Atoi(os.Getenv("TUBO_VERBOSITY"))
	level := strings.ToLower(os.Getenv("TUBO_LOG_LEVEL"))
	if verbosity < 1 && level != "info" && level != "debug" && level != "trace" {
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s info "+format+"\n", append([]any{time.Now().UTC().Format(time.RFC3339)}, args...)...)
}

func (envLogger) Warnf(format string, args ...any) {
	if os.Getenv("TUBO_QUIET") == "1" || os.Getenv("TUBO_LOG_LEVEL") == "error" {
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s warn "+format+"\n", append([]any{time.Now().UTC().Format(time.RFC3339)}, args...)...)
}

func loggerFrom(ctx context.Context) Logger {
	if ctx != nil {
		if l, ok := ctx.Value(loggerKey{}).(Logger); ok {
			return l
		}
	}
	return envLogger{}
}

func runtimeInfof(ctx context.Context, format string, args ...any) {
	loggerFrom(ctx).Infof(format, args...)
}

func runtimeWarnf(ctx context.Context, format string, args ...any) {
	loggerFrom(ctx).Warnf(format, args...)
}

func pathEvents(ctx context.Context) func(string) {
	logger := loggerFrom(ctx)
	return func(code string) { logger.Infof("reachability event=%s", code) }
}

func safeLogError(err error) string {
	if err == nil {
		return ""
	}
	value := strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", " "), "\r", " ")
	if len(value) > 512 {
		return value[:512] + "..."
	}
	return value
}
