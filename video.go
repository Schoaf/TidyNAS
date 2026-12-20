package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const kindVideo = "video"

// Where FFmpeg can be: a package of SynoCommunity reads more formats than the one that belongs to DSM.
var ffmpegPaths = []string{"/var/packages/ffmpeg*/target/bin/ffmpeg", "/usr/bin/ffmpeg", "/bin/ffmpeg"}

// ffmpeg returns the path of the best FFmpeg, or "" when there is none.
func ffmpeg() string {
	for _, pattern := range ffmpegPaths {
		found, _ := filepath.Glob(pattern)
		slices.Sort(found)
		for _, path := range slices.Backward(found) {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				return path
			}
		}
	}
	return ""
}

const ffmpegTimeout = time.Minute

func runFFmpeg(ctx context.Context, tool string, arguments ...string) (output, messages []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, ffmpegTimeout)
	defer cancel()
	// Only local files, even when a playlist pretends to be a video.
	command := exec.CommandContext(ctx, tool, append([]string{"-nostdin", "-hide_banner", "-threads", "1", "-protocol_whitelist", "file"}, arguments...)...)
	command.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

var (
	ffmpegDuration = regexp.MustCompile(`Duration: (\d+):(\d\d):(\d\d\.\d+)`)
	ffmpegSize     = regexp.MustCompile(`Video: .*?, (\d{2,5})x(\d{2,5})`)
)

// askFFmpeg reads the header of formats that TidyNAS doesn't know itself.
func askFFmpeg(ctx context.Context, path string) (stream, error) {
	tool := ffmpeg()
	if tool == "" {
		return stream{}, errNoHeader
	}
	// Without an output this always ends with an error, after the description of the file.
	_, messages, _ := runFFmpeg(ctx, tool, "-i", "file:"+path)
	result := stream{}
	if match := ffmpegDuration.FindSubmatch(messages); match != nil {
		hours, _ := strconv.Atoi(string(match[1]))
		minutes, _ := strconv.Atoi(string(match[2]))
		seconds, _ := strconv.ParseFloat(string(match[3]), 64)
		result.duration = float64(hours*3600+minutes*60) + seconds
	}
	if match := ffmpegSize.FindSubmatch(messages); match != nil {
		result.width, _ = strconv.Atoi(string(match[1]))
		result.height, _ = strconv.Atoi(string(match[2]))
	}
	if result.duration <= 0 {
		return result, errNoHeader
	}
	return result, nil
}

func readStream(ctx context.Context, open *os.File, file foundFile) (stream, error) {
	result, err := stream{}, errNoHeader
	start := make([]byte, 1<<20)
	count, readError := open.ReadAt(start, 0)
	if readError != nil && !errors.Is(readError, io.EOF) {
		return result, readError
	}
	start = start[:count]
	switch {
	case len(start) >= 12 && slices.Contains([]string{"ftyp", "moov", "mdat", "wide", "free", "skip"}, string(start[4:8])):
		var header []byte
		if header, err = mp4Header(open, file.size); err == nil {
			result, err = parseMP4(header)
		}
	case bytes.HasPrefix(start, []byte("\x1A\x45\xDF\xA3")):
		result, err = parseMKV(start)
	case bytes.HasPrefix(start, []byte("RIFF")):
		result, err = parseAVI(start)
	}
	if err != nil && ctx.Err() == nil {
		return askFFmpeg(ctx, file.path)
	}
	return result, err
}

// videoPrints are the pictures of a video: the preview that DSM made, and some from inside the video.
// They are stored as one byte with flags, then the prints.
type videoPrints struct {
	poster picturePrint
	frames []picturePrint
}

const (
	hasPoster = 1
	hasFrames = 2
)

// framePositions are parts of the duration. The start and the end are often black or the same.
var framePositions = []float64{0.2, 0.5, 0.8}

func (v videoPrints) encode() []byte {
	result := []byte{0}
	if v.poster != nil {
		result[0] |= hasPoster
		result = append(result, v.poster...)
	}
	if len(v.frames) == len(framePositions) {
		result[0] |= hasFrames
		for _, frame := range v.frames {
			result = append(result, frame...)
		}
	}
	return result
}

func decodeVideoPrints(data []byte) videoPrints {
	result := videoPrints{}
	if len(data) == 0 {
		return result
	}
	flags, data := data[0], data[1:]
	if flags&hasPoster != 0 && len(data) >= printBytes {
		result.poster, data = data[:printBytes], data[printBytes:]
	}
	if flags&hasFrames != 0 && len(data) >= printBytes*len(framePositions) {
		for range framePositions {
			result.frames, data = append(result.frames, picturePrint(data[:printBytes])), data[printBytes:]
		}
	}
	return result
}

func readVideo(ctx context.Context, open *os.File, file foundFile) (details, []byte, error) {
	found, err := readStream(ctx, open, file)
	if err != nil {
		return details{}, nil, err
	}
	prints := videoPrints{}
	if data := synologyThumbnail(file, thumbnailSizes["small"]); data != nil {
		if picture, err := decodeScaled(bytes.NewReader(data), 320); err == nil {
			prints.poster = newPrint(picture)
		}
	}
	return details{Width: found.width, Height: found.height, Duration: found.duration, Taken: found.created}, prints.encode(), nil
}

// readFrames is for videos that have the same length as another one.
func readFrames(ctx context.Context, open *os.File, file foundFile) (details, []byte, error) {
	found, data, err := readVideo(ctx, open, file)
	if err != nil {
		return found, data, err
	}
	prints := decodeVideoPrints(data)
	for _, position := range framePositions {
		frame, err := readFrame(ctx, file.path, found.Duration*position)
		if err != nil {
			return found, data, err // what is known without the pictures still counts
		}
		prints.frames = append(prints.frames, newPrint(frame))
	}
	return found, prints.encode(), nil
}

func readFrame(ctx context.Context, path string, second float64) (image.Image, error) {
	const side = 64
	output, messages, err := runFFmpeg(ctx, ffmpeg(), "-v", "error", "-ss", fmt.Sprintf("%.3f", second), "-i", "file:"+path,
		"-an", "-sn", "-frames:v", "1", "-vf", fmt.Sprintf("scale=%d:%d", side, side), "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
	if err != nil || len(output) < side*side*3 {
		return nil, fmt.Errorf("no picture from FFmpeg: %w: %s", cmp.Or(err, image.ErrFormat), bytes.TrimSpace(messages[:min(300, len(messages))]))
	}
	picture := image.NewRGBA(image.Rect(0, 0, side, side))
	for index := range side * side {
		copy(picture.Pix[4*index:], output[3*index:3*index+3])
		picture.Pix[4*index+3] = 255
	}
	return picture, nil
}

// videosForFrames returns the videos that need pictures, because another one has the same length.
func (s *store) videosForFrames(maker string) ([]indexedFile, error) {
	if ffmpeg() == "" {
		return nil, nil
	}
	videos, err := s.analyzed(kindVideo)
	if err != nil {
		return nil, err
	}
	sortByDuration(videos)
	files := []indexedFile{}
	for index, video := range videos {
		isCandidate := func(other int) bool {
			return other >= 0 && other < len(videos) && isSameLength(video, videos[other]) && video.version() != videos[other].version()
		}
		// Identical files have the same length too, so look past them.
		before, after := index-1, index+1
		for before >= 0 && video.hash != "" && videos[before].hash == video.hash {
			before--
		}
		for after < len(videos) && video.hash != "" && videos[after].hash == video.hash {
			after++
		}
		if (isCandidate(before) || isCandidate(after)) && video.maker != maker && len(decodeVideoPrints(video.prints).frames) == 0 {
			files = append(files, video.indexedFile)
		}
	}
	slices.SortFunc(files, func(a, b indexedFile) int { return cmp.Compare(a.path, b.path) })
	return files, nil
}

func sortByDuration(files []analyzedFile) {
	slices.SortStableFunc(files, func(a, b analyzedFile) int { return cmp.Compare(a.Duration, b.Duration) })
}

// maxLengthDifference is in seconds. Converting a video often cuts or adds a few frames.
const maxLengthDifference = 1

func isSameLength(a, b analyzedFile) bool {
	return a.Duration >= 1 && b.Duration >= 1 && math.Abs(a.Duration-b.Duration) <= maxLengthDifference
}

const minVideoLikeness = 0.93

// isSameVideo compares what both have: pictures from inside, else the preview, else only the names.
func isSameVideo(a, b analyzedFile) bool {
	if !isSameLength(a, b) {
		return false
	}
	first, second := decodeVideoPrints(a.prints), decodeVideoPrints(b.prints)
	if len(first.frames) > 0 && len(second.frames) > 0 {
		compared := 0
		for index, frame := range first.frames {
			other := second.frames[index]
			if frame.contrast() < minContrast && other.contrast() < minContrast {
				continue // both are nearly empty
			}
			if frame.likeness(other) < minVideoLikeness {
				return false
			}
			compared++
		}
		if compared >= 2 {
			return true
		}
	}
	if first.poster != nil && second.poster != nil && first.poster.contrast() >= minContrast && first.poster.likeness(second.poster) >= minLikeness {
		return true
	}
	return plainName(a.path) == plainName(b.path)
}

var (
	nameAddition = regexp.MustCompile(`(?i)[\s._-]*(\(\d+\)|\[[^\]]*\]|\b(copy|kopie)\b(\s*\d+)?|\b(2160|1440|1080|720|576|480|360)[pi]\b|\b(4k|uhd|hd|sd|small|converted|compressed|[hx]\.?26[45]|hevc|avc)\b)`)
	nameSpace    = regexp.MustCompile(`[\s._-]+`)
)

// plainName leaves out what programs add to a name, such as "(1)" or "720p".
func plainName(path string) string {
	name := filepath.Base(path)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	return strings.ToLower(strings.TrimSpace(nameSpace.ReplaceAllString(nameAddition.ReplaceAllString(name, ""), " ")))
}

func groupVideos(ctx context.Context, s *store) error {
	videos, err := s.analyzed(kindVideo)
	if err != nil {
		return err
	}
	groups, err := groupByLength(ctx, videos, kindVideo, isSameVideo)
	if err != nil {
		return err
	}
	return s.saveSimilar(kindVideo, groups)
}

// groupByLength puts each file into the group of the best one that is the same. Only files of nearly
// the same length are compared.
func groupByLength(ctx context.Context, files []analyzedFile, kind string, isSame func(a, b analyzedFile) bool) ([][]analyzedFile, error) {
	sortByDuration(files)
	order := make([]int, len(files))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(a, b int) int { return criteria[kind].compare(files[a], files[b]) })
	isGrouped := make([]bool, len(files))
	groups := [][]analyzedFile{}
	for _, best := range order {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isGrouped[best] {
			continue
		}
		isGrouped[best] = true
		group := []analyzedFile{files[best]}
		start, _ := slices.BinarySearchFunc(files, files[best].Duration-maxLengthDifference, func(file analyzedFile, duration float64) int {
			return cmp.Compare(file.Duration, duration)
		})
		for other := start; other < len(files) && files[other].Duration <= files[best].Duration+maxLengthDifference; other++ {
			if !isGrouped[other] && isSame(files[best], files[other]) {
				isGrouped[other] = true
				group = append(group, files[other])
			}
		}
		if len(group) > 1 {
			groups = append(groups, group)
		}
	}
	return groups, nil
}

// videoThumbnail takes a picture from inside a video when DSM has none.
func videoThumbnail(ctx context.Context, open *os.File, file foundFile, pixels int) ([]byte, error) {
	tool := ffmpeg()
	if tool == "" {
		return nil, image.ErrFormat
	}
	found, err := readStream(ctx, open, file)
	if err != nil {
		return nil, err
	}
	output, messages, err := runFFmpeg(ctx, tool, "-v", "error", "-ss", fmt.Sprintf("%.3f", found.duration*framePositions[0]), "-i", "file:"+file.path,
		"-an", "-sn", "-frames:v", "1", "-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", pixels, pixels),
		"-c:v", "png", "-f", "image2pipe", "pipe:1")
	if err != nil || len(output) == 0 {
		return nil, fmt.Errorf("no picture from FFmpeg: %w: %s", cmp.Or(err, image.ErrFormat), bytes.TrimSpace(messages[:min(300, len(messages))]))
	}
	return makeThumbnail(bytes.NewReader(output), pixels)
}
