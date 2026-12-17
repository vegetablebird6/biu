//go:build ignore

// Run from the biu repository root: go run ./internal/webapi/embedconsole.go ../biu-web
package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

const snapshot = "internal/webapi/console.zip"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/webapi/embedconsole.go FRONTEND_DIR")
		os.Exit(2)
	}
	if err := generate(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(dir string) error {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, name := range []string{"index.html", "app.js", "style.css"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(contents) == 0 {
			return fmt.Errorf("%s is empty", path)
		}
		// Use the first DOS date (1980-01-01) instead of source file metadata.
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, ModifiedDate: 1<<5 | 1})
		if err != nil {
			return err
		}
		if _, err := entry.Write(contents); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(snapshot), ".console-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data.Bytes())
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), snapshot)
}
