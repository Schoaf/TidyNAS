package main

import (
	"image"
	"math"
	"slices"
)

// look describes a photo in a few numbers that tell documents and failed photos from all others.
type look struct {
	Text  float64 `json:"text"`  // share of the picture that looks like dark writing on paper
	Plain float64 `json:"plain"` // share that has nearly the same light gray, like paper
	Color float64 `json:"color"` // average saturation
	Light float64 `json:"light"` // brightness that 99 % of the pixels don't exceed, up to 255
	Focus float64 `json:"focus"` // sharpness of the sharpest part
}

const (
	lookSide = 16 // the size of the parts that a picture is divided into

	minPaperLight  = 90
	maxPaperSpread = 16
	maxPaperColor  = 0.4
	minInk         = 22 // how much darker writing is
	minInkShare    = 0.03
	maxInkShare    = 0.45
	minInkChanges  = 40
	plainSpread    = 20
)

func newLook(picture *image.RGBA) look {
	width, height := picture.Bounds().Dx(), picture.Bounds().Dy()
	gray := make([]int, width*height)
	counts := [256]int{}
	color := 0.0
	for index := range gray {
		pixel := picture.Pix[4*index : 4*index+3]
		red, green, blue := int(pixel[0]), int(pixel[1]), int(pixel[2])
		gray[index] = (299*red + 587*green + 114*blue) / 1000
		counts[gray[index]]++
		if strongest := max(red, green, blue); strongest > 0 {
			color += float64(strongest-min(red, green, blue)) / float64(strongest)
		}
	}
	parts, text, focus := 0, 0, 0.0
	for top := 0; top+lookSide <= height; top += lookSide {
		for left := 0; left+lookSide <= width; left += lookSide {
			parts++
			focus = max(focus, partFocus(gray, width, left, top))
			if isWriting(picture, gray, width, left, top) {
				text++
			}
		}
	}
	round := func(value float64) float64 { return math.Round(value*1000) / 1000 }
	return look{
		Text: round(float64(text) / float64(max(1, parts))), Plain: round(float64(mostOfOneGray(counts)) / float64(len(gray))),
		Color: round(color / float64(len(gray))), Light: float64(brightest(counts, len(gray)/100)), Focus: math.Round(focus),
	}
}

// brightest returns the brightness that only a few pixels exceed.
func brightest(counts [256]int, few int) int {
	for value := 255; value > 0; value-- {
		if few -= counts[value]; few < 0 {
			return value
		}
	}
	return 0
}

// mostOfOneGray counts the pixels around the most frequent light gray.
func mostOfOneGray(counts [256]int) int {
	most := 0
	for value := minPaperLight; value < 256; value++ {
		sum := 0
		for _, count := range counts[value-plainSpread : min(256, value+plainSpread+1)] {
			sum += count
		}
		most = max(most, sum)
	}
	return most
}

// partFocus is the variance of the edges inside a part.
func partFocus(gray []int, width, left, top int) float64 {
	sum, squares := 0.0, 0.0
	for y := top + 1; y < top+lookSide-1; y++ {
		for x := left + 1; x < left+lookSide-1; x++ {
			index := y*width + x
			edge := float64(gray[index-1] + gray[index+1] + gray[index-width] + gray[index+width] - 4*gray[index])
			sum, squares = sum+edge, squares+edge*edge
		}
	}
	const count = (lookSide - 2) * (lookSide - 2)
	return squares/count - sum/count*sum/count
}

// isWriting tells whether a part is light and even like paper, with some thin dark strokes.
func isWriting(picture *image.RGBA, gray []int, width, left, top int) bool {
	values := make([]int, 0, lookSide*lookSide)
	colors := [3]int{}
	for y := top; y < top+lookSide; y++ {
		for x := left; x < left+lookSide; x++ {
			values = append(values, gray[y*width+x])
			for channel := range colors {
				colors[channel] += int(picture.Pix[4*(y*width+x)+channel])
			}
		}
	}
	slices.Sort(values)
	light, middle := values[len(values)*9/10], values[len(values)/2]
	strongest := slices.Max(colors[:])
	if light < minPaperLight || light-middle > maxPaperSpread || float64(strongest-slices.Min(colors[:])) > maxPaperColor*float64(strongest) {
		return false
	}
	dark, _ := slices.BinarySearch(values, light-minInk)
	share := float64(dark) / float64(len(values))
	return share >= minInkShare && share <= maxInkShare && changes(gray, width, left, top, light-minInk) >= minInkChanges
}

// changes counts how often a part turns from light to dark or back. Writing does that often, the edge
// of a thing only once per line.
func changes(gray []int, width, left, top, limit int) int {
	count := 0
	for line := range lookSide {
		for step := 1; step < lookSide; step++ {
			across, down := (top+line)*width+left+step, (top+step)*width+left+line
			if (gray[across] < limit) != (gray[across-1] < limit) {
				count++
			}
			if (gray[down] < limit) != (gray[down-width] < limit) {
				count++
			}
		}
	}
	return count
}
