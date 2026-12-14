// Package demo provides simulated repositories for STACKIT_DEMO.
package demo

import "os"

const demoTrunkBranch = "main"

type demoBranch struct{ Name, SHA string }

func demoBranches() []demoBranch {
	return []demoBranch{
		{Name: "feature/auth-base", SHA: "sha-auth-base"},
		{Name: "feature/auth-validation", SHA: "sha-auth-validation"},
		{Name: "feature/auth-login", SHA: "sha-auth-login"},
		{Name: "feature/auth-oauth", SHA: "sha-auth-oauth"},
		{Name: "feature/auth-oauth-google", SHA: "sha-auth-oauth-google"},
		{Name: "feature/api-refactor", SHA: "sha-api-refactor"},
		{Name: "feature/api-v2", SHA: "sha-api-v2"},
	}
}

// Enabled reports whether demo mode is enabled.
func Enabled() bool {
	return os.Getenv("STACKIT_DEMO") != ""
}
