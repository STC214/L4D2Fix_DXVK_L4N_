//go:build windows

// Package pathguard validates paths before modifying files beneath a known root.
package pathguard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Windows junctions and other reparse points are not always ModeSymlink.
func Linked(info os.FileInfo) bool {
	if attrs, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return true
	}
	return info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
}

func Within(root, path string) error {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return fmt.Errorf("absolute root and target required: %s / %s", root, path)
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("target outside root: %s", path)
	}
	current := filepath.Clean(root)
	// The root itself is also a component: accepting a junction here would
	// bypass every later relative-path check (for example resources -> elsewhere).
	info, err := os.Lstat(current)
	if err == nil {
		if Linked(info) || !info.IsDir() {
			return fmt.Errorf("root must be a plain directory: %s", root)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if Linked(info) {
			return fmt.Errorf("linked target component: %s", current)
		}
		if i+1 < len(parts) && !info.IsDir() {
			return fmt.Errorf("target parent is not a directory: %s", current)
		}
	}
	return nil
}

// FileTarget allows an absent target but rejects an existing directory or
// other non-file before a batch starts replacing or removing any files.
func FileTarget(root, path string) error {
	if err := Within(root, path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if Linked(info) || !info.Mode().IsRegular() {
		return fmt.Errorf("target is not a regular file: %s", path)
	}
	return nil
}
