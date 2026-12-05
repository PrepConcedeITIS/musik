package library

// Library management writes. Deleting an album takes its files out of
// MUSIK_LIBRARY, so the path rules here are the same ones the upload uses:
// nothing may leave the library folder.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// LibraryFile maps a catalog path back to a file inside root. The scanner
// stores absolute paths, so an absolute value is used as it is and a bare name
// is read as relative to root. Anything outside root is refused: a delete can
// never reach past the library.
func LibraryFile(root, stored string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errors.New("библиотека недоступна")
	}
	absRoot = filepath.Clean(absRoot)
	candidate := filepath.Clean(strings.TrimSpace(stored))
	if candidate == "" || candidate == "." {
		return "", errors.New("пустой путь")
	}
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRoot, candidate)
	}
	// Windows paths differ in case and in the separator only, but the prefix
	// has to name this very library: "/music" must not match "/music-backup".
	if len(candidate) <= len(absRoot) || !strings.EqualFold(candidate[:len(absRoot)], absRoot) {
		return "", errors.New("путь вне библиотеки")
	}
	rest := candidate[len(absRoot):]
	if !strings.HasPrefix(rest, `/`) && !strings.HasPrefix(rest, `\`) {
		return "", errors.New("путь вне библиотеки")
	}
	return candidate, nil
}

// DeleteLibraryFile removes one file of the library. abs has to come from
// LibraryFile for the same root. A file that is already gone is not an error.
//
// The folder is resolved through symlinks before the remove, so a link left
// inside the library cannot point the delete at a file outside it.
func DeleteLibraryFile(root, abs string) error {
	if _, err := os.Lstat(abs); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return err
	}
	if !withinPath(realRoot, realDir) {
		return errors.New("папка трека вне библиотеки")
	}
	return os.Remove(abs)
}

// withinPath reports whether path is root itself or lives inside it.
func withinPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
