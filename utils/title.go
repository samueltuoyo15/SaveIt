package utils

import (
	"regexp"
	"strings"
)

var unsafeName = regexp.MustCompile(`[/\\?%*:|"<>\x00-\x1f]`)

// SanitizeTitle turns a media title into a safe download filename stem.
func SanitizeTitle(t string) string {
	t = strings.TrimSpace(unsafeName.ReplaceAllString(t, "-"))
	if r := []rune(t); len(r) > 120 {
		t = string(r[:120])
	}
	if t == "" {
		t = "video"
	}
	return t
}
