// Package screen captures the interactive Windows desktop and encodes it for the relay.
package screen

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"sync"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const (
	defaultWidth   = 1600
	defaultQuality = 80
	minQuality     = 30
	jpegBudget     = 1_150_000
)

var (
	ErrScreenLocked   = errors.New("PC 当前处于锁屏或熄屏状态，无法截屏")
	ErrUnsupported    = errors.New("screen capture is available only on Windows")
	ErrInvalidDisplay = errors.New("invalid display index")
	errJPEGTooLarge   = errors.New("screenshot exceeds the JPEG byte budget")
	captureMu         sync.Mutex
)

// Capture obtains a single monitor image and bounds its encoded relay payload.
func Capture(request protocol.HostScreenshotRequest) (protocol.HostScreenshotResponse, error) {
	if request.Display < 0 {
		return protocol.HostScreenshotResponse{}, fmt.Errorf("%w: %d", ErrInvalidDisplay, request.Display)
	}
	// Keep one native capture buffer and monitor enumeration callback active at a time.
	captureMu.Lock()
	defer captureMu.Unlock()
	img, count, err := captureDisplay(request.Display)
	if err != nil {
		return protocol.HostScreenshotResponse{}, err
	}
	capturedAt := time.Now().UTC()
	width, quality := captureOptions(request)
	data, width, height, err := encodeScreenshot(img, width, quality)
	if err != nil {
		return protocol.HostScreenshotResponse{}, err
	}
	return protocol.HostScreenshotResponse{
		MimeType: "image/jpeg", Width: width, Height: height, Display: request.Display,
		DisplayCount: count, SizeBytes: len(data), CapturedAt: capturedAt,
		DataBase64: base64.StdEncoding.EncodeToString(data),
	}, nil
}

func captureOptions(request protocol.HostScreenshotRequest) (width, quality int) {
	width, quality = request.MaxWidth, request.Quality
	if width == 0 {
		width = defaultWidth
	}
	if quality == 0 {
		quality = defaultQuality
	}
	return max(320, min(2560, width)), max(minQuality, min(95, quality))
}

func validateDisplay(display, count int) error {
	if display < 0 || display >= count {
		return fmt.Errorf("%w: %d (display count %d)", ErrInvalidDisplay, display, count)
	}
	return nil
}

type budgetBuffer struct {
	bytes.Buffer
}

func (b *budgetBuffer) Write(data []byte) (int, error) {
	if len(data) > jpegBudget-b.Len() {
		return 0, errJPEGTooLarge
	}
	return b.Buffer.Write(data)
}

func encodeScreenshot(img *image.RGBA, maxWidth, quality int) ([]byte, int, int, error) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if width > maxWidth {
		height = int(max(1, int64(height)*int64(maxWidth)/int64(width)))
		width = maxWidth
	}
	var output budgetBuffer
	for {
		scaled := resize(img, width, height)
		for q := quality; ; q = max(minQuality, q-10) {
			output.Reset()
			err := jpeg.Encode(&output, scaled, &jpeg.Options{Quality: q})
			if err == nil {
				return output.Bytes(), width, height, nil
			}
			if !errors.Is(err, errJPEGTooLarge) {
				return nil, 0, 0, fmt.Errorf("encode screenshot: %w", err)
			}
			if q == minQuality {
				break
			}
		}
		if width == 1 && height == 1 {
			return nil, 0, 0, errJPEGTooLarge
		}
		width, height = max(1, width*3/4), max(1, height*3/4)
	}
}

func resize(src *image.RGBA, width, height int) *image.RGBA {
	srcWidth, srcHeight := src.Bounds().Dx(), src.Bounds().Dy()
	if srcWidth == width && srcHeight == height {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	// Sample the centre of each destination pixel in the physical image.
	for y := range height {
		srcY := int(int64(2*y+1) * int64(srcHeight) / int64(2*height))
		srcRow, dstRow := src.Pix[srcY*src.Stride:], dst.Pix[y*dst.Stride:]
		for x := range width {
			srcX := int(int64(2*x+1) * int64(srcWidth) / int64(2*width))
			copy(dstRow[4*x:4*x+4], srcRow[4*srcX:4*srcX+4])
		}
	}
	return dst
}
