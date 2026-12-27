// Package spec has the schema of the hop protocol, for programs that check lines.
package spec

import _ "embed"

// Schema is a JSON schema. The lines are in its $defs: request, input and frame.
//
//go:embed schema/v1.json
var Schema []byte
