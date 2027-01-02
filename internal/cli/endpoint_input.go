package cli

import "github.com/origama/tubo/internal/app"

// Thin aliases keep call sites and tests stable; validation lives in
// internal/app so the SDK enforces identical rules.
func validateServiceTarget(target string) error { return app.ValidateServiceTarget(target) }

func validHostPort(address string, allowZero bool) bool { return app.ValidHostPort(address, allowZero) }
