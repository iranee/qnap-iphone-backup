package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"unsafe"

	"iphonebackup/internal/backupstore"
)

// Only the explicitly supported Linux/amd64 syscall. Never fall back to Rename.
func registrationRenameNoReplace(from, to string) error {
	a, err := registrationDirectory(filepath.Dir(from))
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := registrationDirectory(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer b.Close()
	x, err := syscall.BytePtrFromString(filepath.Base(from))
	if err != nil {
		return err
	}
	y, err := syscall.BytePtrFromString(filepath.Base(to))
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(316, a.Fd(), uintptr(unsafe.Pointer(x)), b.Fd(), uintptr(unsafe.Pointer(y)), 1, 0)
	if errno != 0 {
		return &os.LinkError{Op: "renameat2(RENAME_NOREPLACE)", Old: from, New: to, Err: errno}
	}
	return nil
}

// Walk every ancestor by directory FD: neither ancestors nor final components
// may be symlinks. All callers supply canonical absolute paths.
func registrationDirectory(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, backupstore.ErrUnsafe
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "/")
	if path == "/" {
		return f, nil
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		next, e := syscall.Openat(int(f.Fd()), part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		f.Close()
		if e != nil {
			return nil, e
		}
		f = os.NewFile(uintptr(next), path)
	}
	return f, nil
}

func registrationOpen(path string, flags int, mode os.FileMode) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, backupstore.ErrUnsafe
	}
	d, err := registrationDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	fd, err := syscall.Openat(int(d.Fd()), filepath.Base(path), flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, uint32(mode.Perm()))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

type registrationImage struct {
	path string
	data []byte
	info os.FileInfo
}

func registrationRead(path string) (registrationImage, error) {
	r := registrationImage{path: path}
	f, err := registrationOpen(path, os.O_RDONLY, 0)
	if err != nil {
		return r, err
	}
	defer f.Close()
	r.info, err = f.Stat()
	if err != nil {
		return r, err
	}
	s, ok := r.info.Sys().(*syscall.Stat_t)
	if !ok || !r.info.Mode().IsRegular() || r.info.Mode() != r.info.Mode().Perm() || s.Nlink != 1 || r.info.Size() > 16<<20 {
		return r, backupstore.ErrUnsafe
	}
	r.data, err = io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil {
		return r, err
	}
	after, err := f.Stat()
	if err != nil {
		return r, err
	}
	if int64(len(r.data)) != r.info.Size() || !registrationSameStat(r.info, after) {
		return r, backupstore.ErrChanged
	}
	return r, nil
}

func registrationSameStat(a, b os.FileInfo) bool {
	x, xok := a.Sys().(*syscall.Stat_t)
	y, yok := b.Sys().(*syscall.Stat_t)
	return xok && yok && os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && x.Uid == y.Uid && x.Gid == y.Gid && x.Nlink == y.Nlink && x.Ctim == y.Ctim
}

func (r registrationImage) unchanged() error {
	now, err := registrationRead(r.path)
	if err != nil {
		return err
	}
	if !registrationSameStat(r.info, now.info) || !bytes.Equal(r.data, now.data) {
		return fmt.Errorf("source/candidate drift: %s: %w", r.path, backupstore.ErrChanged)
	}
	return nil
}

// DisallowUnknownFields alone accepts duplicate and case-aliased keys. Validate
// exact struct field names recursively as well, including nested config values.
func registrationDecode(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := registrationJSONValue(d, reflect.TypeOf(target).Elem()); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return backupstore.ErrInvalid
	}
	return decodeStrictJSON(data, target)
}

func registrationJSONValue(d *json.Decoder, typ reflect.Type) error {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return nil
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	} // Type checking is done by the normal decoder.
	switch delim {
	case '{':
		fields := map[string]reflect.Type{}
		if typ.Kind() == reflect.Struct {
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				name := strings.Split(f.Tag.Get("json"), ",")[0]
				if name == "-" || f.PkgPath != "" {
					continue
				}
				if name == "" {
					name = f.Name
				}
				fields[name] = f.Type
			}
		}
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return e
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return fmt.Errorf("duplicate JSON field: %v", key)
			}
			seen[name] = true
			child, ok := fields[name]
			if typ.Kind() == reflect.Map {
				child, ok = typ.Elem(), true
			}
			if !ok {
				return fmt.Errorf("unexpected JSON field: %s", name)
			}
			if e = registrationJSONValue(d, child); e != nil {
				return e
			}
		}
	case '[':
		if typ.Kind() != reflect.Slice && typ.Kind() != reflect.Array {
			return backupstore.ErrInvalid
		}
		for d.More() {
			if err := registrationJSONValue(d, typ.Elem()); err != nil {
				return err
			}
		}
	default:
		return backupstore.ErrInvalid
	}
	_, err = d.Token()
	return err
}

func registrationAbsent(path string) error {
	f, err := registrationDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer f.Close()
	// Linux O_PATH|O_NOFOLLOW observes even a dangling symlink or special file,
	// without opening its device or leaving the already pinned parent directory.
	const oPath = 0x200000
	fd, err := syscall.Openat(int(f.Fd()), filepath.Base(path), oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err == nil {
		err = syscall.Close(fd)
	}
	return fmt.Errorf("destination exists or cannot be checked: %s: %w", path, errors.Join(backupstore.ErrConflict, err))
}
