//go:build windows

package screen

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"
)

const (
	desktopReadObjects = 0x0001
	objectName         = 2
	monitorPrimary     = 1
	copySource         = 0x00CC0020
	captureLayered     = 0x40000000
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	gdi32                        = syscall.NewLazyDLL("gdi32.dll")
	openInputDesktop             = user32.NewProc("OpenInputDesktop")
	closeDesktop                 = user32.NewProc("CloseDesktop")
	getUserObjectInformation     = user32.NewProc("GetUserObjectInformationW")
	setThreadDPIAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	enumDisplayMonitors          = user32.NewProc("EnumDisplayMonitors")
	getMonitorInfo               = user32.NewProc("GetMonitorInfoW")
	enumDisplaySettings          = user32.NewProc("EnumDisplaySettingsW")
	getDC                        = user32.NewProc("GetDC")
	releaseDC                    = user32.NewProc("ReleaseDC")
	getDeviceCaps                = gdi32.NewProc("GetDeviceCaps")
	createCompatibleBitmap       = gdi32.NewProc("CreateCompatibleBitmap")
	createCompatibleDC           = gdi32.NewProc("CreateCompatibleDC")
	deleteObject                 = gdi32.NewProc("DeleteObject")
	deleteDC                     = gdi32.NewProc("DeleteDC")
	selectObject                 = gdi32.NewProc("SelectObject")
	bitBlt                       = gdi32.NewProc("BitBlt")
	getDIBits                    = gdi32.NewProc("GetDIBits")
)

type rect struct {
	left, top, right, bottom int32
}

type monitorInfo struct {
	size   uint32
	bounds rect
	work   rect
	flags  uint32
	device [32]uint16
}

// displayMode follows DEVMODEW, with its union represented by the display fields.
type displayMode struct {
	deviceName                                                                                     [32]uint16
	spec, driverVersion, size, driverExtra                                                         uint16
	fields                                                                                         uint32
	x, y                                                                                           int32
	orientation, fixedOutput                                                                       uint32
	color, duplex, yResolution, ttOption, collate                                                  int16
	formName                                                                                       [32]uint16
	logPixels                                                                                      uint16
	bitsPerPel, width, height, displayFlags, displayFrequency                                      uint32
	icmMethod, icmIntent, mediaType, ditherType, reserved1, reserved2, panningWidth, panningHeight uint32
}

type monitor struct {
	x, y, width, height int32
	primary             bool
}

type bitmapInfoHeader struct {
	size, width, height              int32
	planes, bitCount                 uint16
	compression, imageSize           uint32
	xPixelsPerMeter, yPixelsPerMeter int32
	colorsUsed, importantColors      uint32
}

type bitmapInfo struct {
	header bitmapInfoHeader
	colors [1]uint32
}

type monitorScan struct {
	monitors     []monitor
	physicalRect bool
	err          error
}

// EnumDisplayMonitors invokes its callback synchronously. Capture serializes
// the scan; a single callback avoids allocating a native callback on each call.
var currentMonitorScan *monitorScan
var monitorCallback = syscall.NewCallback(collectMonitor)

func collectMonitor(handle, _, _, _ uintptr) uintptr {
	var info monitorInfo
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := getMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info))); ok == 0 {
		currentMonitorScan.err = fmt.Errorf("read monitor information: %w", err)
		return 0
	}
	screen := monitor{
		x: info.bounds.left, y: info.bounds.top,
		width: info.bounds.right - info.bounds.left, height: info.bounds.bottom - info.bounds.top,
		primary: info.flags&monitorPrimary != 0,
	}
	var mode displayMode
	mode.size = uint16(unsafe.Sizeof(mode))
	// EnumDisplaySettingsW reports physical pixels regardless of thread DPI.
	if ok, _, _ := enumDisplaySettings.Call(uintptr(unsafe.Pointer(&info.device[0])), ^uintptr(0), uintptr(unsafe.Pointer(&mode))); ok != 0 {
		screen.x, screen.y = mode.x, mode.y
		screen.width, screen.height = int32(mode.width), int32(mode.height)
	} else if !currentMonitorScan.physicalRect {
		return 1
	}
	if screen.width > 0 && screen.height > 0 {
		currentMonitorScan.monitors = append(currentMonitorScan.monitors, screen)
	}
	return 1
}

func captureDisplay(display int) (*image.RGBA, int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := checkInputDesktop(); err != nil {
		return nil, 0, err
	}
	var scan monitorScan
	if setThreadDPIAwarenessContext.Find() == nil {
		// Use per-monitor v2 if available, or the original per-monitor context.
		previous, _, _ := setThreadDPIAwarenessContext.Call(^uintptr(3))
		if previous == 0 {
			previous, _, _ = setThreadDPIAwarenessContext.Call(^uintptr(2))
		}
		if previous != 0 {
			scan.physicalRect = true
			defer setThreadDPIAwarenessContext.Call(previous)
		}
	}
	currentMonitorScan = &scan
	ok, _, err := enumDisplayMonitors.Call(0, 0, monitorCallback, 0)
	currentMonitorScan = nil
	if scan.err != nil {
		return nil, 0, scan.err
	}
	if ok == 0 {
		return nil, 0, fmt.Errorf("enumerate monitors: %w", err)
	}
	if len(scan.monitors) == 0 {
		return nil, 0, ErrScreenLocked
	}
	slices.SortStableFunc(scan.monitors, func(left, right monitor) int {
		if left.primary == right.primary {
			return 0
		}
		if left.primary {
			return -1
		}
		return 1
	})
	if err := validateDisplay(display, len(scan.monitors)); err != nil {
		return nil, 0, err
	}
	img, err := captureMonitor(scan.monitors[display], scan.physicalRect)
	return img, len(scan.monitors), err
}

func checkInputDesktop() error {
	desktop, _, err := openInputDesktop.Call(0, 0, desktopReadObjects)
	if desktop == 0 {
		return fmt.Errorf("open input desktop: %w: %v", ErrScreenLocked, err)
	}
	defer closeDesktop.Call(desktop)
	// Only the interactive Default desktop can be captured. Never switch to
	// Winlogon, UAC, or another input desktop even if the handle can be opened.
	var name [256]uint16
	var needed uint32
	ok, _, err := getUserObjectInformation.Call(
		desktop, objectName, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&needed)),
	)
	if ok == 0 {
		return fmt.Errorf("read input desktop: %w: %v", ErrScreenLocked, err)
	}
	if !strings.EqualFold(syscall.UTF16ToString(name[:]), "Default") {
		return ErrScreenLocked
	}
	return nil
}

func captureMonitor(screen monitor, perMonitorAware bool) (*image.RGBA, error) {
	width, height := uintptr(screen.width), uintptr(screen.height)
	const maxInt = int(^uint(0) >> 1)
	if int64(screen.width)*int64(screen.height) > int64(maxInt/4) {
		return nil, errors.New("monitor dimensions exceed the image buffer size")
	}
	source, _, err := getDC.Call(0)
	if source == 0 {
		return nil, fmt.Errorf("get screen device context: %w: %v", ErrScreenLocked, err)
	}
	defer releaseDC.Call(0, source)
	if !perMonitorAware && isVirtualizedScreen(source) {
		return nil, errors.New("screen device context does not expose physical pixels")
	}
	bitmap, _, err := createCompatibleBitmap.Call(source, width, height)
	if bitmap == 0 {
		return nil, fmt.Errorf("create screenshot bitmap: %w", err)
	}
	defer deleteObject.Call(bitmap)
	memory, _, err := createCompatibleDC.Call(source)
	if memory == 0 {
		return nil, fmt.Errorf("create screenshot device context: %w", err)
	}
	defer deleteDC.Call(memory)
	previous, _, err := selectObject.Call(memory, bitmap)
	if previous == 0 || previous == ^uintptr(0) {
		return nil, fmt.Errorf("select screenshot bitmap: %w", err)
	}
	copied, _, copyErr := bitBlt.Call(memory, 0, 0, width, height, source, uintptr(screen.x), uintptr(screen.y), copySource|captureLayered)
	// GetDIBits requires a bitmap that is not selected into a DC.
	restored, _, restoreErr := selectObject.Call(memory, previous)
	if copied == 0 {
		return nil, fmt.Errorf("copy display pixels: %w: %v", ErrScreenLocked, copyErr)
	}
	if restored == 0 || restored == ^uintptr(0) {
		return nil, fmt.Errorf("restore screenshot device context: %w", restoreErr)
	}
	img := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	info := bitmapInfo{header: bitmapInfoHeader{
		size: int32(unsafe.Sizeof(bitmapInfoHeader{})), width: screen.width, height: -screen.height, planes: 1, bitCount: 32,
	}}
	read, _, err := getDIBits.Call(source, bitmap, 0, height, uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&info)), 0)
	if read != height {
		return nil, fmt.Errorf("read screenshot bitmap: %w", err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2], img.Pix[i+3] = img.Pix[i+2], img.Pix[i], 255
	}
	return img, nil
}

func isVirtualizedScreen(dc uintptr) bool {
	const (
		horizontalResolution        = 8
		verticalResolution          = 10
		desktopVerticalResolution   = 117
		desktopHorizontalResolution = 118
	)
	logicalWidth, _, _ := getDeviceCaps.Call(dc, horizontalResolution)
	logicalHeight, _, _ := getDeviceCaps.Call(dc, verticalResolution)
	physicalWidth, _, _ := getDeviceCaps.Call(dc, desktopHorizontalResolution)
	physicalHeight, _, _ := getDeviceCaps.Call(dc, desktopVerticalResolution)
	return (physicalWidth != 0 && logicalWidth != physicalWidth) ||
		(physicalHeight != 0 && logicalHeight != physicalHeight)
}
