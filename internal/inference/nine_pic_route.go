package inference

import (
	"context"

	"github.com/kafuneri/captcha-tools-go/internal/vision"
)

type ninePicOutcome struct {
	indices []int
	scores  []float32
	err     error
}

// predictNinePic acquires the nine-pic model group and classifies the cells.
// Any load or inference error is returned so Nine can fall back to PDL.
func (r *Registry) predictNinePic(ctx context.Context, cells []*vision.RGB, prompt *vision.RGB) ninePicOutcome {
	lease, err := r.acquire(ctx, "ninepic")
	if err != nil {
		return ninePicOutcome{err: err}
	}
	defer lease.Release()
	resource, ok := lease.Resource().(*NinePicResource)
	if !ok {
		return ninePicOutcome{err: errNinePicResource}
	}
	indices, scores, err := resource.Predict(ctx, cells, prompt)
	return ninePicOutcome{indices: indices, scores: scores, err: err}
}

func maxNinePicScore(outcome ninePicOutcome) float32 {
	var maximum float32
	for _, score := range outcome.scores {
		if score > maximum {
			maximum = score
		}
	}
	return maximum
}

// mergeNinePic adds nine-pic cells that are not already selected and whose
// hint probability clears threshold, preserving the original cell order.
func mergeNinePic(base []vision.GridPoint, outcome ninePicOutcome, threshold float32) []vision.GridPoint {
	seen := make(map[[2]int]bool, len(base))
	merged := make([]vision.GridPoint, 0, len(base)+len(outcome.indices))
	for _, cell := range base {
		key := [2]int{cell.Row, cell.Col}
		seen[key] = true
		merged = append(merged, cell)
	}
	for i, index := range outcome.indices {
		if i >= len(outcome.scores) || outcome.scores[i] < threshold {
			continue
		}
		cell := vision.GridPoint{Row: index/3 + 1, Col: index%3 + 1}
		key := [2]int{cell.Row, cell.Col}
		if seen[key] {
			continue
		}
		seen[key] = true
		merged = append(merged, cell)
	}
	return merged
}
