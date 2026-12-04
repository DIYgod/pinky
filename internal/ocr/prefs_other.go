//go:build !darwin

package ocr

// preferredLanguages is empty off macOS: Windows.Media.Ocr falls back to
// the user's profile languages by itself.
func preferredLanguages() []string { return nil }
