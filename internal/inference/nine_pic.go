package inference

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kafuneri/captcha-tools-go/internal/vision"
	ort "github.com/yalue/onnxruntime_go"
)

const ninePicHintCount = 90

var errNinePicResource = errors.New("nine-pic resource has unexpected type")

// NinePicResource runs the standalone nine-pic ResNet and keeps the 90 hint
// images used to decide which category the prompt belongs to.
type NinePicResource struct {
	Session *Session
	Hints   []*vision.RGB
}

func (r *NinePicResource) Close() error {
	if r == nil || r.Session == nil {
		return nil
	}
	return r.Session.Close()
}

// LoadNinePic loads model.onnx plus hints/hint_<n>.jpg from directory.
func LoadNinePic(ctx context.Context, library, directory string) (*NinePicResource, error) {
	hints, err := loadNinePicHints(filepath.Join(directory, "hints"))
	if err != nil {
		return nil, err
	}
	session, err := OpenSession(ctx, library, filepath.Join(directory, "model.onnx"), []string{"input.1"}, []string{"191"})
	if err != nil {
		return nil, fmt.Errorf("load nine-pic: %w", err)
	}
	return &NinePicResource{Session: session, Hints: hints}, nil
}

func loadNinePicHints(directory string) ([]*vision.RGB, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("nine-pic hints: %w", err)
	}
	byIndex := make(map[int]*vision.RGB, ninePicHintCount)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		if !strings.HasPrefix(base, "hint_") {
			continue
		}
		index, parseErr := strconv.Atoi(strings.TrimPrefix(base, "hint_"))
		if parseErr != nil || index < 0 || index >= ninePicHintCount {
			return nil, fmt.Errorf("nine-pic hint %q has an invalid index", entry.Name())
		}
		data, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("nine-pic hint %q: %w", entry.Name(), readErr)
		}
		image, decodeErr := vision.RGBFromBytes(data)
		if decodeErr != nil {
			return nil, fmt.Errorf("nine-pic hint %q: %w", entry.Name(), decodeErr)
		}
		byIndex[index] = image
	}
	hints := make([]*vision.RGB, ninePicHintCount)
	for i := 0; i < ninePicHintCount; i++ {
		if byIndex[i] == nil {
			return nil, fmt.Errorf("nine-pic hints: missing hint_%d.jpg", i)
		}
		hints[i] = byIndex[i]
	}
	return hints, nil
}

// Predict classifies the nine cells, matches the prompt against the hint set
// and returns the cells whose argmax equals the hint category together with
// each cell's probability for that category.
//
// A prompt that matches no hint (standard deviation above
// vision.NinePicHintThreshold) yields an empty selection and no error.
func (r *NinePicResource) Predict(ctx context.Context, cells []*vision.RGB, prompt *vision.RGB) ([]int, []float32, error) {
	if r == nil || r.Session == nil {
		return nil, nil, fmt.Errorf("nine-pic resource is not loaded")
	}
	category, deviation, err := vision.GuessNinePicCategory(prompt, r.Hints)
	if err != nil {
		return nil, nil, err
	}
	if deviation > vision.NinePicHintThreshold {
		return nil, nil, nil
	}
	input, err := vision.PreprocessNinePic(cells)
	if err != nil {
		return nil, nil, err
	}
	tensor, err := ort.NewTensor(shape4(input.Shape), input.Data)
	if err != nil {
		return nil, nil, err
	}
	outputs, err := r.Session.Run(ctx, []ort.Value{tensor})
	if err != nil {
		return nil, nil, err
	}
	if len(outputs) != 1 || len(outputs[0].Shape) != 2 {
		return nil, nil, fmt.Errorf("unexpected nine-pic output shape")
	}
	rows, classes := int(outputs[0].Shape[0]), int(outputs[0].Shape[1])
	probabilities, err := vision.NinePicProbabilities(outputs[0].Float32, rows, classes)
	if err != nil {
		return nil, nil, err
	}
	indices, scores := vision.NinePicSelect(probabilities, category)
	return indices, scores, nil
}
