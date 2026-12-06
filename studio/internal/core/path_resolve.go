package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

func ptr[T any](v T) *T { return &v }

func cloneValPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func uuid() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return hex.EncodeToString(b[:])
}

func clone[T any](v T) T {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return v
	}
	return deepCloneValue(rv).Interface().(T)
}

func needsDeepClone(k reflect.Kind) bool {
	switch k {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Struct, reflect.Interface, reflect.Array:
		return true
	default:
		return false
	}
}

func deepCloneValue(v reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		dst := reflect.New(v.Type().Elem())
		dst.Elem().Set(deepCloneValue(v.Elem()))
		return dst
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		dst := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		if !needsDeepClone(v.Type().Elem().Kind()) {
			reflect.Copy(dst, v)
		} else {
			for i := range v.Len() {
				dst.Index(i).Set(deepCloneValue(v.Index(i)))
			}
		}
		return dst
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		dst := reflect.MakeMapWithSize(v.Type(), v.Len())
		it := v.MapRange()
		for it.Next() {
			dst.SetMapIndex(deepCloneValue(it.Key()), deepCloneValue(it.Value()))
		}
		return dst
	case reflect.Struct:
		dst := reflect.New(v.Type()).Elem()
		dst.Set(v)
		for i := range v.NumField() {
			f := dst.Field(i)
			if f.CanSet() && needsDeepClone(f.Kind()) {
				f.Set(deepCloneValue(v.Field(i)))
			}
		}
		return dst
	case reflect.Array:
		dst := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			dst.Index(i).Set(deepCloneValue(v.Index(i)))
		}
		return dst
	case reflect.Interface:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		return deepCloneValue(v.Elem())
	default:
		return v
	}
}

func writeFileAtomic(dir, destPath string, payload []byte, mode os.FileMode) error {
	return writeFileTempCommit(dir, destPath, payload, mode, true, false)
}

func writeFileAtomicPath(destPath string, payload []byte, dirMode, fileMode os.FileMode) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	return writeFileTempCommit(dir, destPath, payload, fileMode, true, false)
}

func writeFileExclusive(destPath string, payload []byte, dirMode, fileMode os.FileMode) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	return writeFileTempCommit(dir, destPath, payload, fileMode, true, true)
}

func writeFileTempCommit(dir, destPath string, payload []byte, mode os.FileMode, syncFile, exclusive bool) error {
	tmp, err := os.CreateTemp(dir, ".inferyard-atomic-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if mode != 0 {
		if err := tmp.Chmod(mode); err != nil {
			cleanup()
			return err
		}
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return err
	}
	if syncFile {
		if err := tmp.Sync(); err != nil {
			cleanup()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if exclusive {
		err = os.Link(tmpPath, destPath)
		_ = os.Remove(tmpPath)
		return err
	}
	if err := renameRetryWindows(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func Resolve(root, path string) (string, error) {
	if root == "" || path == "" || strings.ContainsRune(path, 0) {
		return "", errors.New("invalid path")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	root, e := canonical(root)
	if e != nil {
		return "", e
	}
	path, e = canonical(path)
	if e != nil {
		return "", e
	}
	rel, e := filepath.Rel(root, path)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("outside root")
	}
	return path, nil
}

func canonical(p string) (string, error) {
	p = filepath.Clean(p)
	resolved, e := filepath.EvalSymlinks(p)
	if e == nil {
		return resolved, nil
	}
	if !os.IsNotExist(e) {
		return "", e
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", e
	}
	r, e := canonical(parent)
	if e != nil {
		return "", e
	}
	return filepath.Join(r, filepath.Base(p)), nil
}
