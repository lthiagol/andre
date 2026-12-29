//go:build !linux && !darwin

package link

func swapNames(int, string, string) error { return errNoSwap }

func renameToFree(int, string, string) error { return errNoSwap }
