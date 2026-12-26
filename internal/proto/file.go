package proto

import "time"

// File is one entry of a list.
type File struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"` // file, folder, link, other
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}
