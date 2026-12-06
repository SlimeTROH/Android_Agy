package screen

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"math/rand"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestCaptureOptions(t *testing.T) {
	for _, tc := range []struct {
		request        protocol.HostScreenshotRequest
		width, quality int
	}{
		{width: 1600, quality: 80},
		{request: protocol.HostScreenshotRequest{MaxWidth: 120, Quality: 10}, width: 320, quality: 30},
		{request: protocol.HostScreenshotRequest{MaxWidth: 4096, Quality: 100}, width: 2560, quality: 95},
	} {
		width, quality := captureOptions(tc.request)
		if width != tc.width || quality != tc.quality {
			t.Fatalf("captureOptions(%+v) = %d, %d; want %d, %d", tc.request, width, quality, tc.width, tc.quality)
		}
	}
}

func TestEncodeScreenshotResizesPreservingAspect(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	data, width, height, err := encodeScreenshot(img, 640, 80)
	if err != nil {
		t.Fatal(err)
	}
	if width != 640 || height != 320 {
		t.Fatalf("returned image size = %dx%d; want 640x320", width, height)
	}
	assertJPEGSize(t, data, width, height)
}

func TestEncodeScreenshotEnforcesJPEGByteBudget(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2560, 1800))
	random := rand.New(rand.NewSource(19))
	_, _ = random.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var unbounded bytes.Buffer
	if err := jpeg.Encode(&unbounded, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if unbounded.Len() <= jpegBudget {
		t.Fatal("uncompressed fixture did not exercise the JPEG budget")
	}
	data, width, height, err := encodeScreenshot(img, img.Bounds().Dx(), 95)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > jpegBudget {
		t.Fatalf("encoded screenshot has %d bytes; budget is %d", len(data), jpegBudget)
	}
	assertJPEGSize(t, data, width, height)
}

func TestValidateDisplay(t *testing.T) {
	for _, index := range []int{-1, 2, 100} {
		if err := validateDisplay(index, 2); !errors.Is(err, ErrInvalidDisplay) {
			t.Errorf("index %d: expected invalid display error, got %v", index, err)
		}
	}
	for _, index := range []int{0, 1} {
		if err := validateDisplay(index, 2); err != nil {
			t.Errorf("index %d: %v", index, err)
		}
	}
}

func assertJPEGSize(t *testing.T, data []byte, width, height int) {
	t.Helper()
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != width || config.Height != height {
		t.Fatalf("JPEG size = %dx%d; want %dx%d", config.Width, config.Height, width, height)
	}
}
