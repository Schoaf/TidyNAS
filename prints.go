package main

import (
	"image"
	"math"
	"math/bits"

	"golang.org/x/image/draw"
)

const (
	printSide  = 16
	colorSide  = 4
	printBytes = printSide*printSide + 2*colorSide*colorSide
)

// picturePrint is a tiny version of a picture: 16×16 gray values, then 4×4 values for each of two colors.
// Pictures that look the same have nearly the same print, whatever their size and format.
type picturePrint []byte

func newPrint(picture image.Image) picturePrint {
	small := image.NewRGBA(image.Rect(0, 0, printSide, printSide))
	draw.BiLinear.Scale(small, small.Bounds(), picture, picture.Bounds(), draw.Src, nil)
	result := make(picturePrint, printBytes)
	colors := [2][colorSide * colorSide]float64{}
	const block = printSide / colorSide
	for y := range printSide {
		for x := range printSide {
			pixel := small.RGBAAt(x, y)
			red, green, blue := float64(pixel.R), float64(pixel.G), float64(pixel.B)
			gray := 0.299*red + 0.587*green + 0.114*blue
			result[y*printSide+x] = byte(gray + 0.5)
			cell := y/block*colorSide + x/block
			colors[0][cell] += (128 + 0.564*(blue-gray)) / (block * block)
			colors[1][cell] += (128 + 0.713*(red-gray)) / (block * block)
		}
	}
	for index := range colors {
		for cell, value := range colors[index] {
			result[printSide*printSide+index*len(colors[index])+cell] = byte(min(255, max(0, value+0.5)))
		}
	}
	return result
}

func (p picturePrint) gray() []byte { return p[:printSide*printSide] }

// contrast is the standard deviation of the gray values. Nearly empty pictures can't be compared.
func (p picturePrint) contrast() float64 {
	var sum, squares float64
	for _, value := range p.gray() {
		sum += float64(value)
		squares += float64(value) * float64(value)
	}
	count := float64(printSide * printSide)
	return math.Sqrt(max(0, squares/count-sum/count*sum/count))
}

// likeness is the correlation of the gray values: 1 for the same picture, around 0 for unrelated ones.
// It ignores whether one is brighter or has more contrast.
func (p picturePrint) likeness(other picturePrint) float64 {
	var sumA, sumB, squaresA, squaresB, products int64
	a, b := p.gray(), other.gray()
	for index, value := range a {
		x, y := int64(value), int64(b[index])
		sumA, sumB = sumA+x, sumB+y
		squaresA, squaresB, products = squaresA+x*x, squaresB+y*y, products+x*y
	}
	count := int64(len(a))
	spread := math.Sqrt(float64(count*squaresA-sumA*sumA)) * math.Sqrt(float64(count*squaresB-sumB*sumB))
	if spread == 0 {
		return 0
	}
	return float64(count*products-sumA*sumB) / spread
}

func (p picturePrint) colorDifference(other picturePrint) float64 {
	sum := 0
	for index := printSide * printSide; index < printBytes; index++ {
		sum += max(int(p[index]), int(other[index])) - min(int(p[index]), int(other[index]))
	}
	return float64(sum) / (2 * colorSide * colorSide)
}

// key tells for each of 8×8 cells whether the next one to the right, and the one below, is brighter.
type key [2]uint64

func (p picturePrint) key() key {
	const side = printSide / 2
	cells := [side * side]int{}
	for index, value := range p.gray() {
		cells[index/printSide/2*side+index%printSide/2] += int(value)
	}
	result := key{}
	for y := range side {
		for x := range side {
			cell := cells[y*side+x]
			if cells[y*side+(x+1)%side] > cell {
				result[0] |= 1 << (y*side + x)
			}
			if cells[(y+1)%side*side+x] > cell {
				result[1] |= 1 << (y*side + x)
			}
		}
	}
	return result
}

func (k key) distance(other key) int {
	return bits.OnesCount64(k[0]^other[0]) + bits.OnesCount64(k[1]^other[1])
}

const (
	keyParts = 8
	partBits = 16
)

func (k key) part(index int) uint16 { return uint16(k[index/4] >> (index % 4 * partBits)) }

// keyIndex finds similar keys without comparing each with every other one. Keys that differ in fewer
// than 16 bits have at least one of the 8 parts in common, apart from a single bit.
type keyIndex struct {
	starts  [keyParts][]int32 // where the entries of each value begin
	entries [keyParts][]int32 // positions of the keys, by value
}

func newKeyIndex(keys []key) *keyIndex {
	index := &keyIndex{}
	for part := range keyParts {
		starts := make([]int32, 1<<partBits+1)
		for _, key := range keys {
			starts[int(key.part(part))+1]++
		}
		for value := range 1 << partBits {
			starts[value+1] += starts[value]
		}
		entries, next := make([]int32, len(keys)), append([]int32{}, starts...)
		for position, key := range keys {
			value := key.part(part)
			entries[next[value]] = int32(position)
			next[value]++
		}
		index.starts[part], index.entries[part] = starts, entries
	}
	return index
}

// near calls visit for all keys that can be similar, some of them more than once.
func (i *keyIndex) near(wanted key, visit func(position int32)) {
	for part := range keyParts {
		value := wanted.part(part)
		for bit := range partBits + 1 {
			other := value
			if bit < partBits {
				other ^= 1 << bit
			}
			for _, position := range i.entries[part][i.starts[part][other]:i.starts[part][int(other)+1]] {
				visit(position)
			}
		}
	}
}

// sharpness is higher the more fine details a picture has. Only compare pictures of the same size.
func sharpness(picture *image.RGBA) float64 {
	width, height := picture.Bounds().Dx(), picture.Bounds().Dy()
	gray := func(x, y int) float64 {
		pixel := picture.RGBAAt(x, y)
		return 0.299*float64(pixel.R) + 0.587*float64(pixel.G) + 0.114*float64(pixel.B)
	}
	var sum, squares, count float64
	for y := 1; y < height-1; y++ {
		for x := 1; x < width-1; x++ {
			edge := gray(x-1, y) + gray(x+1, y) + gray(x, y-1) + gray(x, y+1) - 4*gray(x, y)
			sum, squares, count = sum+edge, squares+edge*edge, count+1
		}
	}
	if count == 0 {
		return 0
	}
	return math.Round(squares/count - sum/count*sum/count)
}
