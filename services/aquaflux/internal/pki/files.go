package pki

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

type Owner struct {
	UID, GID int
}

func readFile(path string) ([]byte, bool, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, err
	}

	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, false, fmt.Errorf("%s must be a regular file with one link", path)
	}

	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err == nil && len(data) == 1<<20 {
		err = fmt.Errorf("%s is too large", path)
	}

	return data, true, err
}

func setPermissions(path string, mode os.FileMode, owner Owner) error {
	if err := os.Chown(path, owner.UID, owner.GID); err != nil {
		return err
	}

	return os.Chmod(path, mode)
}

func ensureDirectory(path string, mode os.FileMode, owner Owner) error {
	for current := path; current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return err
		}

		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory without symlinks", current)
		}
	}

	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}

	return setPermissions(path, mode, owner)
}

func writeFile(path string, data []byte, mode os.FileMode, owner Owner) error {
	current, exists, err := readFile(path)
	if err != nil {
		return err
	}

	if exists && bytes.Equal(current, data) {
		return setPermissions(path, mode, owner)
	}

	f, err := os.CreateTemp(filepath.Dir(path), ".pki-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	if _, err := f.Write(data); err != nil {
		return err
	}

	if err := f.Chown(owner.UID, owner.GID); err != nil {
		return err
	}

	if err := f.Chmod(mode); err != nil {
		return err
	}

	if err := f.Sync(); err != nil {
		return err
	}

	if err := f.Close(); err != nil {
		return err
	}

	return os.Rename(f.Name(), path)
}
