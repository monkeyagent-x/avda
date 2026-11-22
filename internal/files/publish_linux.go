//go:build linux

package files

import "golang.org/x/sys/unix"

func publish(from int, name string, to int, dest string) error {
	return unix.Renameat2(from, name, to, dest, unix.RENAME_NOREPLACE)
}

func publishFile(from int, name string, to int, dest string) error {
	return unix.Renameat2(from, name, to, dest, unix.RENAME_NOREPLACE)
}
