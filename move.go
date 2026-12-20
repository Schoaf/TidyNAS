package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// partPrefix starts the name of a file that is still being copied.
const partPrefix = ".tidynas-part-"

type moveRequest struct {
	fileRef
	Folder string `json:"folder"`
}

// moveToFolder moves a file into an existing folder. When its name is taken there, it gets a number.
func (c *cleaner) moveToFolder(ctx context.Context, request moveRequest, batch string) error {
	file, err := c.store.file(request.fileRef)
	if err != nil {
		return err
	}
	folder := filepath.Clean(request.Folder)
	if _, err := c.shareOf(filepath.Join(folder, "file")); err != nil {
		return err
	}
	if info, err := os.Lstat(folder); err != nil {
		return err
	} else if !info.IsDir() || isInsideSystemFolder(folder) {
		return userError{message: "The target is not a normal folder."}
	}
	target, err := freeName(folder, filepath.Base(file.path))
	if err != nil {
		return err
	}
	return c.move(ctx, file, target, batch)
}

func isInsideSystemFolder(folder string) bool {
	for part := range strings.SplitSeq(folder, "/") {
		if isSkippedFolder(part) {
			return true
		}
	}
	return false
}

func freeName(folder, name string) (string, error) {
	extension := filepath.Ext(name)
	for number := 1; number < 1000; number++ {
		candidate := filepath.Join(folder, name)
		if number > 1 {
			candidate = filepath.Join(folder, strings.TrimSuffix(name, extension)+"-"+strconv.Itoa(number)+extension)
		}
		if _, err := os.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", userError{message: "There is no free name in the target folder."}
}

// move renames a file, or copies it when the target is in another shared folder.
func (c *cleaner) move(ctx context.Context, file indexedFile, target, batch string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := expectUnchanged(file.foundFile); err != nil {
		return err
	}
	part := filepath.Join(filepath.Dir(target), partPrefix+batch)
	row, err := c.store.Exec(`INSERT INTO moves (batch, source, target, part, size, mtime, hash, is_settled) VALUES (?, ?, ?, ?, ?, ?, ?, 0)`,
		batch, file.path, target, part, file.size, file.mtime, file.hash)
	if err != nil {
		return err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return err
	}
	err = renameToNew(file.path, target)
	if errors.Is(err, syscall.EXDEV) {
		err = copyAndRemove(ctx, file.foundFile, target, part)
	}
	if err != nil {
		_, deleteError := c.store.Exec("DELETE FROM moves WHERE id = ?", id)
		return errors.Join(err, deleteError)
	}
	return c.store.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE moves SET is_settled = 1 WHERE id = ?", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM files WHERE path IN (?, ?)", file.path, target); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO files (path, size, mtime, scan, hash) VALUES (?, ?, ?, 0, ?)", target, file.size, file.mtime, file.hash); err != nil {
			return err
		}
		for _, table := range []string{"details", "similar", "clutter"} {
			if _, err := tx.Exec("UPDATE OR REPLACE "+table+" SET path = ? WHERE path = ?", target, file.path); err != nil {
				return err
			}
		}
		return nil
	})
}

func expectUnchanged(file foundFile) error {
	info, err := os.Lstat(file.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != file.size || info.ModTime().UnixNano() != file.mtime {
		return errFileChanged
	}
	return nil
}

// copyAndRemove removes the source only after the copy was read back from the disk and is the same.
func copyAndRemove(ctx context.Context, file foundFile, target, part string) (err error) {
	defer func() {
		if err != nil {
			if removeError := os.Remove(part); removeError != nil && !errors.Is(removeError, fs.ErrNotExist) {
				log.Printf("remove %s: %v", part, removeError)
			}
		}
	}()
	sourceHash, err := hashUnchanged(file, func(source *os.File) (string, error) { return copyTo(ctx, source, part) })
	if err != nil {
		return err
	}
	modified := time.Unix(0, file.mtime)
	if err := os.Chtimes(part, modified, modified); err != nil {
		return err
	}
	copied, err := openRegular(part)
	if err != nil {
		return err
	}
	copyHash, err := hashAll(ctx, copied, func(int) {})
	if err = errors.Join(err, copied.Close()); err != nil {
		return err
	}
	if copyHash != sourceHash {
		return errors.New("the copy differs from the original")
	}
	if err := expectUnchanged(file); err != nil {
		return err
	}
	if err := renameToNew(part, target); err != nil {
		return err
	}
	if err := syncFolder(filepath.Dir(target)); err != nil {
		return errors.Join(err, os.Remove(target))
	}
	if err := os.Remove(file.path); err != nil {
		return errors.Join(err, os.Remove(target))
	}
	return nil
}

func copyTo(ctx context.Context, source *os.File, part string) (string, error) {
	// The usual mode, so that DSM applies the permissions of the target folder.
	target, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	for err == nil {
		var count int
		if err = ctx.Err(); err == nil {
			count, err = source.Read(buffer)
		}
		if count > 0 {
			hash.Write(buffer[:count])
			if _, writeError := target.Write(buffer[:count]); writeError != nil {
				err = writeError
			}
		}
	}
	if errors.Is(err, io.EOF) {
		err = target.Sync()
	}
	return hex.EncodeToString(hash.Sum(nil)), errors.Join(err, target.Close())
}

func syncFolder(path string) error {
	folder, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

type movedFile struct {
	id           int64
	source, part string
	file         indexedFile // at its new place
	isSettled    bool
}

func (s *store) moved(condition string, arguments ...any) ([]movedFile, error) {
	rows, err := s.Query("SELECT id, source, target, part, size, mtime, hash, is_settled FROM moves WHERE "+condition, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []movedFile{}
	for rows.Next() {
		var item movedFile
		if err := rows.Scan(&item.id, &item.source, &item.file.path, &item.part, &item.file.size, &item.file.mtime, &item.file.hash, &item.isSettled); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (c *cleaner) undoMoves(ctx context.Context, batch string, result *cleanupResult) error {
	items, err := c.store.moved("batch = ? AND is_settled = 1", batch)
	if err != nil {
		return err
	}
	for _, item := range items {
		err := os.MkdirAll(filepath.Dir(item.source), 0o755)
		if err == nil {
			err = c.move(ctx, item.file, item.source, result.Batch)
		}
		if err != nil {
			result.fail(item.file.path, err)
			continue
		}
		result.Moved++
		if _, err := c.store.Exec("DELETE FROM moves WHERE id = ?", item.id); err != nil {
			return err
		}
	}
	return nil
}

// recoverMoves tidies up after the package ended while it moved a file. The next scan updates the index.
func (c *cleaner) recoverMoves() error {
	items, err := c.store.moved("is_settled = 0")
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := os.Remove(item.part); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("remove %s: %v", item.part, err)
			continue
		}
		if _, err := c.store.Exec("DELETE FROM moves WHERE id = ?", item.id); err != nil {
			return err
		}
	}
	return nil
}
