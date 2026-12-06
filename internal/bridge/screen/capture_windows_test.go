//go:build windows

package screen

import (
	"testing"
	"unsafe"
)

func TestWindowsCaptureStructureLayout(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got, want uintptr
	}{
		{"MONITORINFOEXW", unsafe.Sizeof(monitorInfo{}), 104},
		{"DEVMODEW", unsafe.Sizeof(displayMode{}), 220},
		{"DEVMODEW.dmPosition", unsafe.Offsetof(displayMode{}.x), 76},
		{"DEVMODEW.dmPelsWidth", unsafe.Offsetof(displayMode{}.width), 172},
		{"BITMAPINFOHEADER", unsafe.Sizeof(bitmapInfoHeader{}), 40},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: got %d bytes, want %d", tc.name, tc.got, tc.want)
		}
	}
}
