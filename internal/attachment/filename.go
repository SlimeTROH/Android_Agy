package attachment

import (
	"path"
	"strings"
	"unicode"
)

// Filename preserves the last component as a portable Windows and Unix basename.
func Filename(input string) string {
	name := path.Base(strings.ReplaceAll(input, "\\", "/"))
	name = strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || strings.ContainsRune(`<>:"/\|?*`, char) {
			return '_'
		}
		return char
	}, name)
	name = strings.TrimFunc(name, func(char rune) bool { return char == '.' || unicode.IsSpace(char) })
	if name == "" || name == "_" {
		return "attachment"
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsDeviceName(strings.ToUpper(strings.TrimSpace(stem))) {
		name = "_" + name
	}
	const maxBytes = 180
	if len(name) > maxBytes {
		extension := path.Ext(name)
		if len(extension) > 24 {
			extension = ""
		}
		for index := range name {
			if index >= maxBytes-len(extension)-3 {
				return name[:index] + extension
			}
		}
	}
	return name
}

func windowsDeviceName(stem string) bool {
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
		return true
	}
	prefix := strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")
	return prefix && strings.Contains("|1|2|3|4|5|6|7|8|9|¹|²|³|", "|"+stem[3:]+"|")
}
