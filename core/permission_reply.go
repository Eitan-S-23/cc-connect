package core

import "strings"

// Permission words inside assignments, quotations or negations are not consent.
// Keep explicit short replies and platform @mentions without scanning prose.
func explicitPermissionDecision(content string) string {
	if len(content) > 512 || strings.ContainsAny(content, "\r\n\"'`{}[]<>") {
		return ""
	}
	var words []string
	for _, word := range strings.Fields(strings.ToLower(content)) {
		if strings.HasPrefix(word, "@") && len(word) > 1 {
			continue
		}
		word = strings.TrimFunc(word, permissionTokenSeparator)
		if word != "" {
			words = append(words, word)
		}
	}
	for len(words) > 0 && (words[0] == "please" || words[0] == "hey") {
		words = words[1:]
	}
	for len(words) > 0 && (words[len(words)-1] == "please" || words[len(words)-1] == "thanks") {
		words = words[:len(words)-1]
	}
	if len(words) == 0 {
		return ""
	}
	joined := strings.Join(words, " ")
	for _, phrase := range approveAllPhrases {
		if joined == phrase {
			return "allow-all"
		}
	}
	if len(words) != 1 {
		return ""
	}
	for _, entry := range []struct {
		words    []string
		decision string
	}{{approveAllSingleTokens, "allow-all"}, {allowKeywords, "allow"}, {denyKeywords, "deny"}} {
		for _, word := range entry.words {
			if joined == word {
				return entry.decision
			}
		}
	}
	return ""
}
