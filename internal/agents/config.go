package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// entry is one part of a JSON object, in the order of the file.
type entry struct {
	key   string
	value json.RawMessage
}

func readObject(b []byte) ([]entry, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil {
		return nil, err
	} else if t != json.Delim('{') {
		return nil, errors.New("it is not a JSON object")
	}
	var all []entry
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		e := entry{key: key.(string)} // in an object, a key is always a string
		if err := d.Decode(&e.value); err != nil {
			return nil, err
		}
		all = append(all, e)
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("there is more after its end")
	}
	return all, nil
}

func writeObject(all []entry) (json.RawMessage, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range all {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(e.key)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(e.value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func find(all []entry, key string) int {
	for i, e := range all {
		if e.key == key {
			return i
		}
	}
	return -1
}

// withServer adds hop to a file with a list of MCP servers, or changes it there.
// All else stays as it is, also its order.
func withServer(file []byte, server any) ([]byte, error) {
	if len(bytes.TrimSpace(file)) == 0 {
		file = []byte("{}")
	}
	all, err := readObject(file)
	if err != nil {
		return nil, err
	}
	const list = "mcpServers"
	at := find(all, list)
	if at < 0 {
		at = len(all)
		all = append(all, entry{list, json.RawMessage("{}")})
	}
	servers, err := readObject(all[at].value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", list, err)
	}
	b, err := json.Marshal(server)
	if err != nil {
		return nil, err
	}
	if i := find(servers, "hop"); i >= 0 {
		servers[i].value = b
	} else {
		servers = append(servers, entry{"hop", b})
	}
	if all[at].value, err = writeObject(servers); err != nil {
		return nil, err
	}
	one, err := writeObject(all)
	if err != nil {
		return nil, err
	}
	var text bytes.Buffer
	if err := json.Indent(&text, one, "", "  "); err != nil {
		return nil, err
	}
	return append(text.Bytes(), '\n'), nil
}

// editConfig changes nothing when it can't read the file, such as one with comments.
func editConfig(path string, server any) error {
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
	b, err := withServer(old, server)
	if err != nil {
		return fmt.Errorf("can't change %s, so it stays as it is: %w", path, err)
	}
	return store.WriteAtomic(path, b, mode)
}

func hasServer(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var c struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	return json.Unmarshal(b, &c) == nil && c.MCPServers["hop"] != nil
}
