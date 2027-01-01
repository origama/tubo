package sdk

import (
	"errors"

	"github.com/origama/tubo/internal/app"
)

// Sentinels for errors.Is. Every error returned by this package matches
// exactly one of them when its class is known.
var (
	ErrInvalidInput  = errors.New("tubo: invalid input")
	ErrNotFound      = errors.New("tubo: not found")
	ErrDenied        = errors.New("tubo: authorization denied")
	ErrUnreachable   = errors.New("tubo: unreachable")
	ErrConflict      = errors.New("tubo: conflict")
	ErrUnavailable   = errors.New("tubo: unavailable")
	ErrPersistence   = errors.New("tubo: persistence failed")
	ErrUnsupported   = errors.New("tubo: unsupported")
	ErrClosed        = errors.New("tubo: node closed")
	errUnclassified  = errors.New("tubo: error")
	sentinelForClass = map[string]error{
		app.ClassInvalidInput:    ErrInvalidInput,
		app.ClassNotFound:        ErrNotFound,
		app.ClassAuthDenied:      ErrDenied,
		app.ClassUnreachable:     ErrUnreachable,
		app.ClassConflict:        ErrConflict,
		app.ClassRuntimeUnavail:  ErrUnavailable,
		app.ClassReadinessFailed: ErrUnavailable,
		app.ClassPersistence:     ErrPersistence,
		app.ClassUnsupported:     ErrUnsupported,
	}
)

// Error carries a stable class and the underlying cause. Message text is for
// humans and may change; branch with errors.Is against the Err* sentinels.
type Error struct {
	class     error
	cause     error
	Op        string
	Retryable bool
}

func (e *Error) Error() string { return e.cause.Error() }

// Unwrap exposes both the class sentinel and the cause.
func (e *Error) Unwrap() []error { return []error{e.class, e.cause} }

func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	var existing *Error
	if errors.As(err, &existing) {
		return err
	}
	class, ok := sentinelForClass[app.Classify(err)]
	if !ok {
		class = errUnclassified
	}
	return &Error{class: class, cause: err, Op: op, Retryable: class == ErrUnreachable || class == ErrUnavailable}
}
