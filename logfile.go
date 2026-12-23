package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// logFileName is where the start script of the package writes what TidyNAS logs. It begins anew at each start.
const logFileName = "tidynas.log"

// maxLogBytes limits how much of the end of the log is shown.
const maxLogBytes = 256 << 10

type logTail struct {
	Lines []string `json:"lines"` // the newest first
	// IsCut tells that older lines were left out.
	IsCut bool `json:"isCut"`
}

// readLogTail returns the end of a log file.
func readLogTail(path string) (logTail, error) {
	result := logTail{Lines: []string{}}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return result, err
	}
	if info.Size() > maxLogBytes {
		result.IsCut = true
		if _, err := file.Seek(-maxLogBytes, io.SeekEnd); err != nil {
			return result, err
		}
	}
	content, err := io.ReadAll(io.LimitReader(file, maxLogBytes))
	if err != nil {
		return result, err
	}
	text := strings.ToValidUTF8(string(content), "�")
	if result.IsCut {
		// The first line is only a part.
		_, text, _ = strings.Cut(text, "\n")
	}
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		if line != "" {
			result.Lines = append(result.Lines, line)
		}
	}
	slices.Reverse(result.Lines)
	return result, nil
}

func (a *app) showLog(*http.Request) (any, error) {
	return readLogTail(filepath.Join(a.dataFolder, logFileName))
}
