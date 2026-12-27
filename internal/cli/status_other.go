//go:build !linux && !darwin

package cli

func lookHere() (*hereStatus, []trouble, error) { return nil, nil, nil }
