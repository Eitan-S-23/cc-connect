//go:build !linux

package credentialguard

func trustedRunner(string) bool { return false }
