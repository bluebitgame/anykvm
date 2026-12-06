//go:build !windows

package rdp

import "anykvm/internal/bridge"

func legacyQSVFrame(bridge.Frame) bool { return false }
func legacyQSVQuant([]byte) byte       { return 22 }

// Non-Windows builds have no native legacy QSV packet transformations.
func alignAVCAccessUnit(data []byte) ([]byte, error) { return data, nil }

func avcRecoveryParameters(data, sps, pps []byte) []byte { return data }
