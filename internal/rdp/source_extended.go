package rdp

import "anykvm/internal/hid"

func (c *SourceClient) SetExtendedFeedbackHandler(handler func(hid.ExtendedInput)) {
	c.mu.Lock()
	c.extendedFeedback = handler
	c.mu.Unlock()
}
func (c *SourceClient) ExtendedInputCapabilities() uint32 {
	if s := c.current(); s != nil {
		return s.digitizerCapabilities() | s.sourceExtensionClient(&s.gamepadExtension).ExtendedCapabilities()
	}
	// Before capture opens this endpoint promises transport plus mouse fallback.
	return hid.CapExtended
}
func (c *SourceClient) SendExtendedInput(e hid.ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if e.Capability()&hid.CapControllerFeedback != 0 {
		return hid.ErrExtendedInputUnsupported
	}
	s := c.current()
	if s == nil {
		return hid.ErrExtendedInputUnsupported
	}
	if e.Capability()&hid.CapPointer != 0 {
		return s.sendDigitizer(e)
	}
	return s.sourceExtensionClient(&s.gamepadExtension).SendExtended(e)
}
func (c *SourceClient) ResetExtendedInput(caps uint32) error {
	s := c.current()
	if s == nil {
		return nil
	}
	if caps&hid.CapPointer != 0 {
		_ = s.resetDigitizer()
	}
	if caps&(hid.CapControllerInput|hid.CapControllerFeedback) != 0 {
		_ = s.sourceExtensionClient(&s.gamepadExtension).ResetExtended()
	}
	return nil
}
