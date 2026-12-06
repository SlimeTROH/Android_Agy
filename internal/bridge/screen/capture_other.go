//go:build !windows

package screen

import "image"

func captureDisplay(int) (*image.RGBA, int, error) {
	return nil, 0, ErrUnsupported
}
