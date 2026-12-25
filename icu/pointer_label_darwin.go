//go:build darwin

package icu

func labelFontFiles(rune) []string {
	return []string{
		"/System/Library/Fonts/SFNS.ttf",
		"/System/Library/Fonts/Hiragino Sans GB.ttc",
		"/System/Library/Fonts/STHeiti Medium.ttc",
		"/System/Library/Fonts/AppleSDGothicNeo.ttc",
		"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
	}
}
