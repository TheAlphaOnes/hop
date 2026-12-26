//go:build !linux && !darwin

package cli

import "context"

func guidedShare(context.Context, *lines) error {
	hop("share") // says what to do instead
	return nil
}

func accessHere() string { return "" }

func manageHere(context.Context, *lines) error { return nil }
