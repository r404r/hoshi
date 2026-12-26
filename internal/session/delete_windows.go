//go:build windows

package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DeleteExact holds every parent directory and deletes through the validated
// file handle. Denying delete sharing prevents rename or replacement while the
// selection is being checked.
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
	var err error
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	volume := filepath.VolumeName(root)
	// Restrict device and UNC paths: their roots can have different namespace semantics.
	if len(volume) != 2 || volume[1] != ':' || strings.EqualFold(root, volume+`\`) || !strings.EqualFold(filepath.Dir(path), root) || !strings.HasSuffix(path, ".jsonl") || strings.Contains(filepath.Base(path), ":") {
		return errors.New("session is outside the selected root")
	}
	fileWrites.Lock()
	defer fileWrites.Unlock()
	rootName, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(rootName, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	handles := []windows.Handle{h}
	defer func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}()
	checkDir := func(h windows.Handle) error {
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return errors.New("invalid session directory")
		}
		return nil
	}
	if err = checkDir(h); err != nil {
		return err
	}
	for _, part := range strings.Split(strings.TrimPrefix(root[len(volume):], `\`), `\`) {
		if part == "" {
			continue
		}
		h, err = openDeleteRelative(h, part, windows.FILE_READ_ATTRIBUTES, windows.FILE_DIRECTORY_FILE)
		if err != nil {
			return err
		}
		handles = append(handles, h)
		if err = checkDir(h); err != nil {
			return err
		}
	}
	h, err = openDeleteRelative(h, filepath.Base(path), windows.GENERIC_READ|windows.DELETE|windows.SYNCHRONIZE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	if err = lockSessionFile(f); err != nil {
		return err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	fileType, err := windows.GetFileType(h)
	if err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || info.NumberOfLinks != 1 || size > maxSessionBytes || fileType != windows.FILE_TYPE_DISK {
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
	// The handle itself identifies the file; deletion cannot be redirected by a rename.
	var current windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &current); err != nil {
		return err
	}
	if current.VolumeSerialNumber != info.VolumeSerialNumber || current.FileIndexHigh != info.FileIndexHigh || current.FileIndexLow != info.FileIndexLow || current.NumberOfLinks != 1 {
		return errors.New("session changed on disk")
	}
	disposition := uint32(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&disposition)), uint32(unsafe.Sizeof(disposition)))
}

func openDeleteRelative(parent windows.Handle, name string, access, options uint32) (windows.Handle, error) {
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &iosb, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, options|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	return h, err
}
