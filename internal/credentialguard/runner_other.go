//go:build !linux

package credentialguard

import "context"

func namespacesAvailable(context.Context) bool { return false }

func trustedRunner(string) bool { return false }
