package store

import "path/filepath"

func SessionsPath() string { return filepath.Join(Home, "sessions") }

func SessionPath(id string) string { return filepath.Join(SessionsPath(), id) }
