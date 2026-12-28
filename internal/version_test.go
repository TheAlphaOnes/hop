package internal

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// The SDK packages have the same version as hop, so there is one version to know.
func TestVersionsMatch(t *testing.T) {
	b, err := os.ReadFile("../sdk/typescript/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Version != proto.Hop {
		t.Errorf("sdk/typescript/package.json is %s, hop is %s", pkg.Version, proto.Hop)
	}

	b, err = os.ReadFile("../sdk/rust/Cargo.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^version = "([^"]+)"`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no version in sdk/rust/Cargo.toml")
	}
	if string(m[1]) != proto.Hop {
		t.Errorf("sdk/rust/Cargo.toml is %s, hop is %s", m[1], proto.Hop)
	}
}
