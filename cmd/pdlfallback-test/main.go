package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/kafuneri/captcha-tools-go/internal/inference"
	"github.com/kafuneri/captcha-tools-go/internal/vision"
	ort "github.com/yalue/onnxruntime_go"
)

type baseline struct {
	Group   string           `json:"group"`
	Records []baselineRecord `json:"records"`
}

type baselineRecord struct {
	File  string   `json:"file"`
	Bytes int      `json:"bytes"`
	Cells [][2]int `json:"cells"`
	Error string   `json:"error"`
}

type testReport struct {
	Test         string   `json:"test"`
	Image        string   `json:"image"`
	ImageSize    int      `json:"image_size"`
	BaselineFile string   `json:"baseline_file,omitempty"`
	Pipeline     string   `json:"pipeline"`
	Expected     [][2]int `json:"expected_cells"`
	Actual       [][2]int `json:"actual_cells,omitempty"`
	Passed       bool     `json:"passed"`
	Duration     string   `json:"duration"`
	Error        string   `json:"error,omitempty"`
}

func main() {
	imagePath := flag.String("image", "testdata/sample-nine.jpg", "nine-grid sample image")
	baselinePath := flag.String("baseline", "testdata/baseline-pdl.json", "Python PDL baseline JSON")
	modelDir := flag.String("model-dir", "model", "ONNX model directory")
	ortPath := flag.String("ort", ".onnxruntime/libonnxruntime.so.1.31.0", "ONNX Runtime shared library")
	outputPath := flag.String("output", "testdata/report-pdl-fallback.json", "JSON report path")
	timeout := flag.Duration("timeout", 3*time.Minute, "inference timeout")
	flag.Parse()

	report := run(*imagePath, *baselinePath, *modelDir, *ortPath, *timeout)
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "encode report:", err)
		os.Exit(2)
	}
	encoded = append(encoded, '\n')

	if *outputPath != "" {
		if err := os.MkdirAll(filepath.Dir(*outputPath), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "create report directory:", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*outputPath, encoded, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write report:", err)
			os.Exit(2)
		}
	}
	_, _ = os.Stdout.Write(encoded)
	if !report.Passed {
		os.Exit(1)
	}
}

func run(imagePath, baselinePath, modelDir, ortPath string, timeout time.Duration) (report testReport) {
	started := time.Now()
	report.Test = "pdl-fallback-pipeline-vs-python-baseline"
	report.Image = imagePath
	report.Pipeline = "CropV3 -> JPEG round-trip -> PreprocessPDL -> PP-HGNetV2-B4 ONNX -> PDLCoordinates"
	defer func() { report.Duration = time.Since(started).String() }()

	imageBytes, err := os.ReadFile(imagePath)
	if err != nil {
		report.Error = fmt.Sprintf("read image: %v", err)
		return
	}
	report.ImageSize = len(imageBytes)

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		report.Error = fmt.Sprintf("read baseline: %v", err)
		return
	}
	var expected baseline
	if err := json.Unmarshal(raw, &expected); err != nil {
		report.Error = fmt.Sprintf("decode baseline: %v", err)
		return
	}
	if expected.Group != "pdl" {
		report.Error = fmt.Sprintf("baseline group must be pdl, got %q", expected.Group)
		return
	}

	var matched []baselineRecord
	for _, record := range expected.Records {
		if record.Bytes == len(imageBytes) {
			matched = append(matched, record)
		}
	}
	if len(matched) != 1 {
		report.Error = fmt.Sprintf("expected exactly one baseline record for image size %d bytes, found %d", len(imageBytes), len(matched))
		return
	}
	if matched[0].Error != "" {
		report.Error = "Python baseline contains an error: " + matched[0].Error
		return
	}
	report.BaselineFile = matched[0].File
	report.Expected = matched[0].Cells

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	image, err := vision.RGBFromBytes(imageBytes)
	if err != nil {
		report.Error = fmt.Sprintf("decode source image: %v", err)
		return
	}
	crops, err := vision.CropV3(image)
	if err != nil {
		report.Error = fmt.Sprintf("CropV3: %v", err)
		return
	}

	// Match the production fallback's ten cropped images and JPEG round-trip.
	roundTripped := make([]*vision.RGB, 10)
	for i, cell := range crops.Cells {
		encoded, encodeErr := vision.EncodeJPEG(cell)
		if encodeErr != nil {
			report.Error = fmt.Sprintf("encode crop %d: %v", i, encodeErr)
			return
		}
		decoded, decodeErr := vision.RGBFromBytes(encoded)
		if decodeErr != nil {
			report.Error = fmt.Sprintf("decode crop %d: %v", i, decodeErr)
			return
		}
		roundTripped[i] = decoded
	}

	input, err := vision.PreprocessPDL(roundTripped)
	if err != nil {
		report.Error = fmt.Sprintf("PreprocessPDL: %v", err)
		return
	}
	if len(input.Shape) != 4 {
		report.Error = fmt.Sprintf("unexpected PDL input shape: %v", input.Shape)
		return
	}

	session, err := inference.OpenSession(ctx, ortPath,
		filepath.Join(modelDir, "PP-HGNetV2-B4.onnx"),
		[]string{"x"},
		[]string{"save_infer_model/scale_0.tmp_0"},
	)
	if err != nil {
		report.Error = fmt.Sprintf("open PDL ONNX session: %v", err)
		return
	}

	tensor, err := ort.NewTensor(
		ort.Shape{int64(input.Shape[0]), int64(input.Shape[1]), int64(input.Shape[2]), int64(input.Shape[3])},
		input.Data,
	)
	if err != nil {
		_ = session.Close()
		_ = inference.DestroyEnvironment()
		report.Error = fmt.Sprintf("create PDL tensor: %v", err)
		return
	}
	outputs, runErr := session.Run(ctx, []ort.Value{tensor})
	closeErr := session.Close()
	destroyErr := inference.DestroyEnvironment()
	if runErr != nil {
		report.Error = fmt.Sprintf("run PDL ONNX: %v", runErr)
		return
	}
	if closeErr != nil {
		report.Error = fmt.Sprintf("close PDL session: %v", closeErr)
		return
	}
	if destroyErr != nil {
		report.Error = fmt.Sprintf("destroy ONNX environment: %v", destroyErr)
		return
	}
	if len(outputs) != 1 || len(outputs[0].Shape) != 2 {
		report.Error = fmt.Sprintf("unexpected PDL output shape")
		return
	}

	cells, err := vision.PDLCoordinates(
		outputs[0].Float32,
		int(outputs[0].Shape[0]),
		int(outputs[0].Shape[1]),
	)
	if err != nil {
		report.Error = fmt.Sprintf("PDLCoordinates: %v", err)
		return
	}
	for _, cell := range cells {
		report.Actual = append(report.Actual, [2]int{cell.Row, cell.Col})
	}

	expectedCells := canonical(report.Expected)
	actualCells := canonical(report.Actual)
	if len(expectedCells) != len(actualCells) {
		report.Error = fmt.Sprintf("cell count mismatch: Python=%v Go=%v", expectedCells, actualCells)
		return
	}
	for i := range expectedCells {
		if expectedCells[i] != actualCells[i] {
			report.Error = fmt.Sprintf("cell mismatch: Python=%v Go=%v", expectedCells, actualCells)
			return
		}
	}
	report.Passed = true
	return
}

func canonical(cells [][2]int) [][2]int {
	out := append([][2]int(nil), cells...)
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] == out[j][0] {
			return out[i][1] < out[j][1]
		}
		return out[i][0] < out[j][0]
	})
	return out
}
