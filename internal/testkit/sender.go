package testkit

import (
	"context"
	"sync"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
)

// MagicLinkSender is a capturing contracts.MagicLinkSender. It records every
// SendMagicLinkInput and can be switched to fail with
// contracts.ErrMagicLinkUnavailable.
type MagicLinkSender struct {
	mu sync.Mutex

	err    error
	inputs []contracts.SendMagicLinkInput
}

// NewMagicLinkSender builds a capturing sender that succeeds.
// Returns: the fake sender.
func NewMagicLinkSender() *MagicLinkSender {
	return &MagicLinkSender{}
}

// SetError makes SendMagicLink fail after recording the input.
// Parameters: err is the error to return (contracts.ErrMagicLinkUnavailable
// to imitate an unavailable delivery channel; nil restores success).
func (s *MagicLinkSender) SetError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// SendMagicLink records the input and returns the configured error.
// Implements contracts.MagicLinkSender.
// Parameters: ctx is ignored, in is the payload to record.
// Returns: the configured error, or nil.
func (s *MagicLinkSender) SendMagicLink(_ context.Context, in contracts.SendMagicLinkInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputs = append(s.inputs, in)
	return s.err
}

// Inputs returns a copy of every recorded payload in call order.
// Returns: the recorded inputs.
func (s *MagicLinkSender) Inputs() []contracts.SendMagicLinkInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contracts.SendMagicLinkInput, len(s.inputs))
	copy(out, s.inputs)
	return out
}

// Last returns the most recently recorded payload.
// Returns: the last input and whether any call was recorded.
func (s *MagicLinkSender) Last() (contracts.SendMagicLinkInput, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.inputs) == 0 {
		return contracts.SendMagicLinkInput{}, false
	}
	return s.inputs[len(s.inputs)-1], true
}

// Reset forgets every recorded payload without changing the error.
func (s *MagicLinkSender) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputs = nil
}

// Compile-time proof that the fake satisfies the contracts seam.
var _ contracts.MagicLinkSender = (*MagicLinkSender)(nil)
