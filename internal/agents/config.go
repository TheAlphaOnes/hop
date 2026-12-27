package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// withServer adds hop to a file with a list of MCP servers, or changes it there.
// All else stays as it is, also comments, which many settings have.
func withServer(file []byte, list string, server any) ([]byte, error) {
	if len(bytes.TrimSpace(file)) == 0 {
		file = []byte("{}\n")
	}
	all, err := hujson.Parse(file)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(server, "    ", "  ")
	if err != nil {
		return nil, err
	}
	hop, err := hujson.Parse(b)
	if err != nil {
		return nil, err
	}
	servers, err := member(&all, list, hujson.Value{Value: &hujson.Object{}}, "")
	if err != nil {
		return nil, err
	}
	entry, err := member(servers, "hop", hop, "  ")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", list, err)
	}
	entry.Value = hop.Value
	return all.Pack(), nil
}

// member finds a part of an object, or adds it at the end, on a line of its own.
func member(in *hujson.Value, name string, fresh hujson.Value, indent string) (*hujson.Value, error) {
	o, ok := in.Value.(*hujson.Object)
	if !ok {
		return nil, errors.New("it is not a JSON object")
	}
	for i := range o.Members {
		if o.Members[i].Name.Value.(hujson.Literal).String() == name {
			return &o.Members[i].Value, nil
		}
	}
	// What stands before the end, such as a comment, stays before the new one.
	comments := strings.TrimRight(string(o.AfterExtra), " \t\r\n")
	m := hujson.ObjectMember{Name: hujson.Value{Value: hujson.String(name)}, Value: fresh}
	m.Name.BeforeExtra = hujson.Extra(comments + "\n" + indent + "  ")
	m.Value.BeforeExtra = hujson.Extra(" ")
	o.AfterExtra = hujson.Extra("\n" + indent)
	if n := len(o.Members); n > 0 && o.Members[n-1].Value.AfterExtra != nil {
		m.Value.AfterExtra = hujson.Extra{} // a comma after the last one, as before
	}
	o.Members = append(o.Members, m)
	return &o.Members[len(o.Members)-1].Value, nil
}

// editConfig changes nothing when it can't read the file.
func editConfig(path, list string, server any) error {
	// It may be a link into a folder with all settings of the user.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, err := withServer(old, list, server)
	if err != nil {
		return fmt.Errorf("can't change %s, so it stays as it is: %w", path, err)
	}
	return store.WriteAtomic(path, b, mode)
}

func hasServer(path, list string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if b, err = hujson.Standardize(b); err != nil {
		return false
	}
	var all map[string]json.RawMessage
	var servers map[string]json.RawMessage
	return json.Unmarshal(b, &all) == nil && json.Unmarshal(all[list], &servers) == nil && servers["hop"] != nil
}
