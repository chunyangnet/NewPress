package httpserver

import (
	"bytes"
	"html"
	"regexp"
)

var (
	feedbackHead   = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
	feedbackScript = regexp.MustCompile(`(?i)<script\s+(?:[^>]*\s)?src=["'][^"']*/newpress-feedback(?:-loader)?\.js(?:[?#][^"']*)?["']`)
	feedbackBundle = regexp.MustCompile(`(?i)<script\s+(?:[^>]*\s)?src=["'][^"']+["'][^>]*\sdata-newpress-feedback=["'][^"']*["'][^>]*>`)
	feedbackConfig = regexp.MustCompile(`(?i)data-newpress-feedback=["']["']`)
)

// Installed themes receive the same error presenter as the built-in UI. Load
// it before other deferred scripts so existing toast entry points can use it.
func withFeedbackAssets(output []byte, bases ...string) []byte {
	head := feedbackHead.FindIndex(output)
	if head == nil {
		return output
	}
	// A theme may bundle the same bridge. Supply the trusted versioned core
	// location without fetching a second copy or deriving it from the theme CDN.
	if bundle := feedbackBundle.FindIndex(output); bundle != nil {
		config := feedbackConfig.FindIndex(output[bundle[0]:bundle[1]])
		if config == nil {
			return output
		}
		start, end := bundle[0]+config[0], bundle[0]+config[1]
		attribute := `data-newpress-feedback="` + html.EscapeString(publicCoreAsset("js/newpress-feedback-loader.js", bases...)) + `"`
		return bytes.Join([][]byte{output[:start], []byte(attribute), output[end:]}, nil)
	}
	if feedbackScript.Match(output) {
		return output
	}
	assets := `<script src="` + publicCoreAsset("js/newpress-feedback-loader.js", bases...) + `" defer></script>`
	return bytes.Join([][]byte{output[:head[1]], []byte(assets), output[head[1]:]}, nil)
}
