package vision

import (
	"fmt"
	"math"
)

const (
	// NinePicCells is the fixed batch size of the nine-pic classifier.
	NinePicCells = 9
	// NinePicSize is the square input size expected by the nine-pic ResNet.
	NinePicSize = 224
	// NinePicHintThreshold is the hint-match acceptance bound copied from the
	// Python collector: matched hints are far below 10, unknown ones near 50.
	NinePicHintThreshold = 10.0
)

// PreprocessNinePic prepares nine V3 cells for the nine-pic ResNet: bilinear
// resize to 224x224, float32 /255 and ImageNet normalization in NCHW order.
func PreprocessNinePic(cells []*RGB) (Tensor, error) {
	var out Tensor
	if len(cells) != NinePicCells {
		return out, fmt.Errorf("vision: nine-pic needs %d cells, got %d", NinePicCells, len(cells))
	}
	pixels := NinePicSize * NinePicSize
	out.Shape = [4]int{NinePicCells, 3, NinePicSize, NinePicSize}
	out.Data = make([]float32, NinePicCells*3*pixels)
	for n, im := range cells {
		if im == nil || im.W <= 0 || im.H <= 0 {
			return Tensor{}, fmt.Errorf("vision: invalid nine-pic cell %d", n)
		}
		resized, err := Resize(im, NinePicSize, NinePicSize, Bilinear)
		if err != nil {
			return Tensor{}, fmt.Errorf("vision: nine-pic cell %d: %w", n, err)
		}
		for c := 0; c < 3; c++ {
			for i := 0; i < pixels; i++ {
				v := float32(resized.Pix[i*3+c]) / 255.0
				out.Data[n*3*pixels+c*pixels+i] = (v - ImageNetMean[c]) / ImageNetStd[c]
			}
		}
	}
	return out, nil
}

// NinePicProbabilities applies a row-wise softmax to [cells, classes] logits.
func NinePicProbabilities(logits []float32, cells, classes int) ([][]float32, error) {
	if cells < 1 || classes < 1 || len(logits) != cells*classes {
		return nil, fmt.Errorf("vision: invalid nine-pic logits cells=%d classes=%d len=%d", cells, classes, len(logits))
	}
	probs := make([][]float32, cells)
	for i := 0; i < cells; i++ {
		row := logits[i*classes : (i+1)*classes]
		maximum := row[0]
		for _, v := range row[1:] {
			if v > maximum {
				maximum = v
			}
		}
		p := make([]float32, classes)
		var sum float64
		for j, v := range row {
			p[j] = float32(math.Exp(float64(v - maximum)))
			sum += float64(p[j])
		}
		if sum <= 0 {
			return nil, fmt.Errorf("vision: nine-pic softmax overflow at cell %d", i)
		}
		for j := range p {
			p[j] = float32(float64(p[j]) / sum)
		}
		probs[i] = p
	}
	return probs, nil
}

// NinePicSelect returns the row-major indices whose argmax equals category and
// the softmax probability of that category for each selected cell.
func NinePicSelect(probs [][]float32, category int) ([]int, []float32) {
	indices := make([]int, 0, len(probs))
	scores := make([]float32, 0, len(probs))
	for i, row := range probs {
		if len(row) == 0 || category < 0 || category >= len(row) {
			continue
		}
		best := 0
		for j := 1; j < len(row); j++ {
			if row[j] > row[best] {
				best = j
			}
		}
		if best == category {
			indices = append(indices, i)
			scores = append(scores, row[category])
		}
	}
	return indices, scores
}

// GuessNinePicCategory reproduces the Python hint matcher: compute the
// population standard deviation of the absolute RGB difference to every hint
// image and return the smallest one.
func GuessNinePicCategory(prompt *RGB, hints []*RGB) (int, float64, error) {
	if prompt == nil || prompt.W <= 0 || prompt.H <= 0 {
		return -1, 0, fmt.Errorf("vision: invalid nine-pic prompt")
	}
	if len(hints) == 0 {
		return -1, math.Inf(1), nil
	}
	bestIndex := -1
	bestStd := math.Inf(1)
	for index, hint := range hints {
		if hint == nil || hint.W != prompt.W || hint.H != prompt.H || hint.Stride != prompt.Stride {
			return -1, 0, fmt.Errorf("vision: hint %d size mismatch", index)
		}
		var sum float64
		for y := 0; y < prompt.H; y++ {
			row := y * prompt.Stride
			for x := 0; x < prompt.W*3; x++ {
				offset := row + x
				diff := math.Abs(float64(prompt.Pix[offset]) - float64(hint.Pix[offset]))
				sum += diff
			}
		}
		count := float64(prompt.W * prompt.H * 3)
		mean := sum / count
		var squares float64
		for y := 0; y < prompt.H; y++ {
			row := y * prompt.Stride
			for x := 0; x < prompt.W*3; x++ {
				offset := row + x
				diff := math.Abs(float64(prompt.Pix[offset]) - float64(hint.Pix[offset]))
				delta := diff - mean
				squares += delta * delta
			}
		}
		std := math.Sqrt(squares / count)
		if std < bestStd {
			bestStd = std
			bestIndex = index
		}
	}
	return bestIndex, bestStd, nil
}
