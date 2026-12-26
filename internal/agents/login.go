package agents

import (
	"path/filepath"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// Login is a key that the owner gave to hop. No sandbox ever sees it.
type Login struct {
	Key string `json:"key"`
	URL string `json:"url,omitempty"` // of a gateway, in place of the real API
}

func (l Login) Address(h harness) string {
	if l.URL != "" {
		return l.URL
	}
	return h.api
}

func loginsPath() string { return filepath.Join(store.Home, "logins.json") }

func LoadLogin(name string) (Login, bool) {
	all := map[string]Login{}
	if err := store.LoadJSON(loginsPath(), &all); err != nil {
		return Login{}, false
	}
	l, ok := all[name]
	return l, ok
}

func UpdateLogins(fn func(map[string]Login)) error {
	unlock, err := store.Lock("logins")
	if err != nil {
		return err
	}
	defer unlock()
	all := map[string]Login{}
	if err := store.LoadJSON(loginsPath(), &all); err != nil {
		return err
	}
	fn(all)
	return store.SaveJSON(loginsPath(), all)
}
