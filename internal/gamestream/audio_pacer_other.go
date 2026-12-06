//go:build !darwin

package gamestream

func newAudioPacer(mediaSocket, int) (audioPacer, error) { return nil, nil }
