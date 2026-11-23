package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/maptile"
)

func encodedImage(t *testing.T, format string) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)

	var buf bytes.Buffer
	var err error
	switch format {
	case JPG:
		err = jpeg.Encode(&buf, img, nil)
	case PNG:
		err = png.Encode(&buf, img)
	default:
		t.Fatalf("unsupported test image format: %s", format)
	}
	if err != nil {
		t.Fatalf("encode %s test image: %v", format, err)
	}
	return buf.Bytes()
}

func TestValidateTileDataAcceptsJPEG(t *testing.T) {
	if err := validateTileData(JPG, encodedImage(t, JPG)); err != nil {
		t.Fatalf("expected valid JPEG tile to pass: %v", err)
	}
}

func TestValidateTileDataAcceptsPNG(t *testing.T) {
	if err := validateTileData(PNG, encodedImage(t, PNG)); err != nil {
		t.Fatalf("expected valid PNG tile to pass: %v", err)
	}
}

func TestValidateTileDataAcceptsWebP(t *testing.T) {
	webpHeader := []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
	if err := validateTileData(WEBP, webpHeader); err != nil {
		t.Fatalf("expected valid WebP tile to pass: %v", err)
	}
}

func TestValidateTileDataRejectsHTMLForJPEG(t *testing.T) {
	err := validateTileData(JPG, []byte("<!doctype html><title>rate limited</title>"))
	if err == nil {
		t.Fatal("expected HTML response to be rejected as a JPEG tile")
	}
}

func TestValidateTileDataRejectsMismatchedImageFormat(t *testing.T) {
	err := validateTileData(JPG, encodedImage(t, PNG))
	if err == nil {
		t.Fatal("expected PNG response to be rejected as a JPEG tile")
	}
}

func TestIsNoImagery(t *testing.T) {
	for _, c := range []struct {
		format, body string
		want         bool
	}{{JPG, PNG, true}, {"jpeg", PNG, true}, {JPG, JPG, false}, {PNG, PNG, false}, {WEBP, PNG, false}} {
		if got := isNoImagery(c.format, encodedImage(t, c.body)); got != c.want {
			t.Errorf("format=%s body=%s: got %v, want %v", c.format, c.body, got, c.want)
		}
	}
	if isNoImagery(JPG, []byte("<!doctype html><title>rate limited</title>")) {
		t.Error("HTML 不是占位图，应当仍按校验失败处理")
	}
}

// JPEG 影像图层拿到 PNG 占位图：写空标记、不算失败，和 404 一样。
func TestTileFetcherMarksNoImagery(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	placeholder := encodedImage(t, PNG)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpg")
		w.Write(placeholder)
	}))
	defer srv.Close()

	dir := t.TempDir()
	task := &Task{File: dir, TileMap: TileMap{Format: JPG}, workers: make(chan maptile.Tile, 1), breaker: testBreaker(2, 0, nil)}
	task.workers <- maptile.New(1, 2, 3)
	task.tileWG.Add(1)
	task.tileFetcher(maptile.New(1, 2, 3), srv.URL+"/{z}/{x}/{y}")

	fi, err := os.Stat(filepath.Join(dir, "3", "1", "2."+JPG))
	if err != nil || fi.Size() != 0 {
		t.Fatalf("应写 0 字节标记文件: fi=%v err=%v", fi, err)
	}
	if task.failed.Load() != 0 || task.attempted.Load() != 1 {
		t.Fatalf("占位图不应算失败: attempted=%d failed=%d", task.attempted.Load(), task.failed.Load())
	}
}

func TestWriteFileMetadataForArchiveConversion(t *testing.T) {
	dir := t.TempDir()
	polygon := orb.Polygon{{
		{62.20, 24.99},
		{62.20, 25.25},
		{62.46, 25.25},
		{62.46, 24.99},
		{62.20, 24.99},
	}}
	task := Task{
		ID:   "smoke-test",
		Name: "google_indian_ocean_smoke",
		File: dir,
		Min:  0,
		Max:  8,
		Layers: []Layer{{
			Zoom:       8,
			Collection: orb.Collection{polygon},
		}},
		TileMap: TileMap{
			Name:   "google_indian_ocean_smoke",
			Format: JPG,
			Schema: "xyz",
		},
	}

	if err := task.writeFileMetadata(); err != nil {
		t.Fatalf("write metadata.json: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		t.Fatalf("read metadata.json: %v", err)
	}
	var metadata map[string]string
	if err := json.Unmarshal(data, &metadata); err != nil {
		t.Fatalf("decode metadata.json: %v", err)
	}

	for key, want := range map[string]string{
		"format":  JPG,
		"minzoom": "0",
		"maxzoom": "8",
		"bounds":  "62.200000,24.990000,62.460000,25.250000",
		"center":  "62.330000,25.120000,4",
	} {
		if got := metadata[key]; got != want {
			t.Errorf("metadata[%q] = %q, want %q", key, got, want)
		}
	}
}

func TestDetectTileFormatPrefersMetadata(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{"format":"jpg"}`), 0644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	tileDir := filepath.Join(dir, "0", "0")
	if err := os.MkdirAll(tileDir, 0755); err != nil {
		t.Fatalf("create tile directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tileDir, "0.png"), encodedImage(t, PNG), 0644); err != nil {
		t.Fatalf("write tile: %v", err)
	}

	cmd := exec.Command("bash", "pmtiles-sync/detect-format.sh", dir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("detect tile format: %v: %s", err, output)
	}
	if got := strings.TrimSpace(string(output)); got != JPG {
		t.Fatalf("detected format = %q, want %q", got, JPG)
	}
}
