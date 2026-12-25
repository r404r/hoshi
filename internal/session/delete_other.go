//go:build !linux && !darwin && !windows

package session

import "errors"

// DeleteExact fails closed where safe descriptor-relative deletion is unavailable.
func DeleteExact(root, path, id, owner string) error {
	return errors.New("safe session deletion is not supported on this platform")
}

// DeletePiAgent fails closed where safe descriptor-relative deletion is unavailable.
func DeletePiAgent(root, path, id string) error {
	return errors.New("safe session deletion is not supported on this platform")
}
