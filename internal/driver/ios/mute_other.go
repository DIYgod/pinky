//go:build !darwin

package ios

import (
	"context"
	"fmt"

	"github.com/DIYgod/pinky/internal/driver"
)

type simMuter struct{}

func (m *simMuter) setMuted(ctx context.Context, udid string, muted bool) error {
	return fmt.Errorf("ios simulator mute: %w", driver.ErrUnsupported)
}

func (m *simMuter) stopAll() {}

// MuteSupported implements driver.Muter.
func (p *SimProvider) MuteSupported(info driver.Info) bool { return false }

// SetMuted implements driver.Muter.
func (p *SimProvider) SetMuted(ctx context.Context, deviceID string, muted bool) error {
	return fmt.Errorf("ios simulator mute: %w", driver.ErrUnsupported)
}

var _ driver.Muter = (*SimProvider)(nil)
