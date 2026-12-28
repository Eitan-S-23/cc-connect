package core

import (
	"bytes"
	"strings"
	"testing"
)

func TestManagedSkillClaudeRelayLimits(t *testing.T) {
	for _, reference := range []string{"", "delegation", "permissions"} {
		guide, err := SkillGuide("relay", reference)
		if err != nil {
			t.Fatal(err)
		}
		if len(guide) > 2000 {
			t.Errorf("reference %q exceeds the 2000-byte CLI guide budget: %d", reference, len(guide))
		}
		guide = strings.Join(strings.Fields(guide), " ")
		for _, required := range []string{"Claude", "--limit full", "--limit readonly", "--limit workspace", "authorization", "authorized task scope", "Never silently"} {
			if !strings.Contains(strings.ToLower(guide), strings.ToLower(required)) {
				t.Errorf("reference %q lacks %q", reference, required)
			}
		}
		if strings.Contains(guide, "--async --limit readonly --message") {
			t.Errorf("reference %q still defaults every target to readonly", reference)
		}
	}
	body := managedSkillBytes(bridgeSkills[1], "test-release")
	for _, required := range []string{"--limit full", "--limit readonly", "--limit workspace", "existing authorization", "never silently"} {
		if !bytes.Contains(body, []byte(required)) {
			t.Errorf("installed managed skill lacks %q", required)
		}
	}
	if !unmodifiedSkill(body) {
		t.Fatal("new managed skill lost its update ownership marker")
	}
}
