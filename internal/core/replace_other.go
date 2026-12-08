//go:build !windows

package core

import "os"

func replaceFile(from, to string, _ bool) error {
	return os.Rename(from, to)
}
