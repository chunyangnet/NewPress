package httpserver

import (
	"bytes"
	"regexp"
)

var (
	feedbackHead   = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
	feedbackScript = regexp.MustCompile(`(?i)<script\s+(?:[^>]*\s)?src=["'][^"']*/newpress-feedback(?:-loader)?\.js(?:[?#][^"']*)?["']`)
)

// Installed themes receive the same error presenter as the built-in UI. Load
// it before other deferred scripts so existing toast entry points can use it.
func withFeedbackAssets(output []byte, bases ...string) []byte {
	head := feedbackHead.FindIndex(output)
	if head == nil {
		return output
	}
	if feedbackScript.Match(output) {
		return output
	}
	assets := `<script src="` + publicCoreAsset("js/newpress-feedback-loader.js", bases...) + `" defer></script>`
	return bytes.Join([][]byte{output[:head[1]], []byte(assets), output[head[1]:]}, nil)
}
