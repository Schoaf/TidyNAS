package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type share struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsReadable bool   `json:"isReadable"`
	IsWritable bool   `json:"isWritable"`
}

const (
	accessWrite  = 2
	accessSearch = 1
)

// listShares finds the shared folders on all volumes and what TidyNAS may do there.
func listShares(volumes string) ([]share, error) {
	roots, err := filepath.Glob(volumes)
	if err != nil {
		return nil, err
	}
	shares := []share{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			// DSM keeps its own data in folders like @appstore and #snapshot.
			if !entry.IsDir() || strings.ContainsAny(entry.Name()[:1], "@#.") || entry.Name() == "lost+found" {
				continue
			}
			path := filepath.Join(root, entry.Name())
			isReadable := canRead(path)
			shares = append(shares, share{
				Name: entry.Name(), Path: path, IsReadable: isReadable,
				IsWritable: isReadable && syscall.Access(path, accessWrite|accessSearch) == nil,
			})
		}
	}
	return shares, nil
}

func canRead(path string) bool {
	folder, err := os.Open(path)
	if err != nil {
		return false
	}
	defer folder.Close()
	if syscall.Access(path, accessSearch) != nil {
		return false
	}
	_, err = folder.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}
