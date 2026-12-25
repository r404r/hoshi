//go:build linux || darwin

package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// DeleteExact removes one directly contained session only when its header ID and
// ownership marker match. It shares the write lock used by Manager writes.
// Unix advisory locks do not stop non-cooperating processes: a process with
// directory write access can replace the entry after the final identity check
// and before unlinkat, potentially causing a different entry to be removed.
// DeletePiAgent removes a Pi Agent session file without requiring a Hoshi owner marker.
func DeletePiAgent(root, path, id string) error {
	return deleteSessionFile(root, path, id, "", false)
}

func DeleteExact(root, path, id, owner string) error {
	if owner == "" {
		return errors.New("missing session selection")
	}
	return deleteSessionFile(root, path, id, owner, true)
}

func deleteSessionFile(root, path, id, owner string, requireOwner bool) error {
	if root == "" || path == "" || id == "" {
		return errors.New("missing session selection")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	if root == string(filepath.Separator) || filepath.Dir(path) != root || !strings.HasSuffix(path, ".jsonl") {
		return errors.New("session is outside the selected root")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	for _, part := range strings.Split(strings.TrimPrefix(root, "/"), "/") {
		if part == "" {
			continue
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if e != nil {
			return e
		}
		fd = next
	}
	defer unix.Close(fd)
	fileWrites.Lock()
	defer fileWrites.Unlock()
	ffd, err := unix.Openat(fd, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(ffd), path)
	defer f.Close()
	if err = lockSessionFile(f); err != nil {
		return err
	}
	var opened, current unix.Stat_t
	if err = unix.Fstat(ffd, &opened); err != nil {
		return err
	}
	if opened.Mode&unix.S_IFMT != unix.S_IFREG || opened.Nlink != 1 || opened.Size > maxSessionBytes {
		return errors.New("invalid session file")
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), maxSessionBytes)
	if !scanner.Scan() {
		return errors.New("missing session header")
	}
	var header Header
	if json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session" || header.ID != id {
		return errors.New("session identity changed")
	}
	if requireOwner {
		owned := false
		for scanner.Scan() {
			var entry Entry
			if json.Unmarshal(scanner.Bytes(), &entry) != nil {
				return errors.New("invalid session record")
			}
			if entry.Type == TypeCustom && entry.CustomType == owner {
				owned = true
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		if !owned {
			return errors.New("session is read-only")
		}
	}
	if err = unix.Fstatat(fd, filepath.Base(path), &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if current.Dev != opened.Dev || current.Ino != opened.Ino || current.Nlink != 1 || current.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("session changed on disk")
	}
	return unix.Unlinkat(fd, filepath.Base(path), 0)
}
