package app

import "strings"

// Error classes. The runtime, use cases and store label failures with a stable
// leading token ("authorization_denied: ..."). Classify recovers it so callers
// (CLI hints, SDK sentinels) branch on a class, never on message text.
const (
	ClassInvalidInput      = "invalid_input"
	ClassNotFound          = "not_found"
	ClassAuthDenied        = "authorization_denied"
	ClassRuntimeUnavail    = "runtime_unavailable"
	ClassReadinessFailed   = "readiness_failed"
	ClassUnreachable       = "unreachable"
	ClassConflict          = "conflict"
	ClassPersistence       = "persistence_failed"
	ClassUnsupported       = "unsupported"
	ClassUnclassified      = ""
	tokenReachUnavailable  = "reachability_unavailable"
	tokenPipeUnreachable   = "pipe_unreachable"
	tokenTargetUnreachable = "target_unreachable"
)

// classOrder fixes precedence when a wrapped message carries several tokens.
var classOrder = []struct{ token, class string }{
	{ClassNotFound, ClassNotFound},
	{ClassAuthDenied, ClassAuthDenied},
	{ClassRuntimeUnavail, ClassRuntimeUnavail},
	{ClassReadinessFailed, ClassReadinessFailed},
	{tokenReachUnavailable, ClassUnreachable},
	{tokenPipeUnreachable, ClassUnreachable},
	{tokenTargetUnreachable, ClassUnreachable},
	{ClassInvalidInput, ClassInvalidInput},
	{ClassConflict + ":", ClassConflict},
	{ClassPersistence, ClassPersistence},
	{ClassUnsupported + ":", ClassUnsupported},
}

// Classify returns the error class of err, or ClassUnclassified.
func Classify(err error) string {
	if err == nil {
		return ClassUnclassified
	}
	msg := err.Error()
	for _, c := range classOrder {
		if strings.Contains(msg, c.token) {
			return c.class
		}
	}
	return ClassUnclassified
}
