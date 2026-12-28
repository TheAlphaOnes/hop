package skills

import (
	"regexp"
	"strings"
	"testing"
)

// Other programs, such as `npx skills`, read the head of the skill too, and leave out a skill that breaks its rules:
// https://agentskills.io/specification
func TestHeadOfTheSkill(t *testing.T) {
	rest, ok := strings.CutPrefix(string(Hop), "---\n")
	if !ok {
		t.Fatal("the skill doesn't start with its head")
	}
	head, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatal("the head of the skill has no end")
	}
	field := func(name string) string {
		m := regexp.MustCompile(`(?m)^` + name + `: (.+)$`).FindStringSubmatch(head)
		if m == nil {
			t.Fatalf("the skill has no %s", name)
		}
		// A bare text with one of these is no valid YAML.
		if strings.Contains(m[1], ": ") || strings.Contains(m[1], " #") {
			t.Errorf("%s needs quotes in YAML: %s", name, m[1])
		}
		return m[1]
	}
	if name := field("name"); name != "hop" {
		t.Errorf("the name is %q, but has to be that of its folder", name)
	}
	if n := len(field("description")); n > 1024 {
		t.Errorf("the description has %d characters, and 1024 are allowed", n)
	}
	if n := len(field("compatibility")); n > 500 {
		t.Errorf("the compatibility has %d characters, and 500 are allowed", n)
	}
}
