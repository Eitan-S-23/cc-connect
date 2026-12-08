package core

import (
	"regexp"
)

// A source-machine path is a hint, never an instruction to upload or remap it.
var relayAbsolutePath = regexp.MustCompile(`(?:^|[\s\x60"'(])(?:[A-Za-z]:[\\/]|\\\\[^\\\s]+\\|/(?:workspace|home|Users|tmp|var|opt|srv)/)`)

func hasRelaySourcePath(message string) bool {
	return relayAbsolutePath.MatchString(message)
}
