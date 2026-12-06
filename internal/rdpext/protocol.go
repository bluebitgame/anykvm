// Package rdpext implements AnyKVM's private RDP feature channels.
package rdpext

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"encoding/binary"
	"fmt"
)

const GamepadChannelName = "gamestream.gamepad"
const CursorChannelName = "gamestream.cursor"
const VideoChannelName = "gamestream.video"
const Version = 1
const HeaderSize = 12
const MaxMessage = 1024
const (
	ServerHello   byte = 1
	ClientHello   byte = 2
	Snapshot      byte = 16
	Vibration     byte = 17
	CursorRequest byte = 32
	CursorResult  byte = 33
	VideoRequest  byte = 48
	VideoResult   byte = 49
	InputEvent    byte = 64
	InputFeedback byte = 65
	InputReset    byte = 66
)
const (
	Controllers uint32 = 1 << iota
	Rumble
	CursorComposition
	VideoEncoding
	KnownCapabilities = Controllers | Rumble | CursorComposition | VideoEncoding | ((hid.CapControllerInput | hid.CapControllerFeedback) << 4)
)
const (
	Applied uint32 = iota
	Unsupported
	Failed
)

var le = binary.LittleEndian

func ExtendedMessage(kind byte, e hid.ExtendedInput) []byte {
	return Message(kind, append([]byte{e.Kind, 0, 0, 0}, e.Data...))
}
func ReadExtended(p []byte) (hid.ExtendedInput, error) {
	if len(p) < 4 || p[1] != 0 || p[2] != 0 || p[3] != 0 {
		return hid.ExtendedInput{}, fmt.Errorf("invalid extended record header")
	}
	e := hid.ExtendedInput{Kind: p[0], Data: p[4:]}
	return e, e.Validate()
}

func Message(kind byte, payload []byte) []byte {
	if len(payload) > MaxMessage-HeaderSize {
		return nil
	}
	p := make([]byte, HeaderSize+len(payload))
	copy(p, "AKRD")
	p[4], p[5] = Version, kind
	le.PutUint32(p[8:], uint32(len(p)))
	copy(p[HeaderSize:], payload)
	return p
}
func Parse(p []byte) (byte, []byte, error) {
	if len(p) < HeaderSize || len(p) > MaxMessage || string(p[:4]) != "AKRD" || p[4] != Version || le.Uint16(p[6:]) != 0 || int(le.Uint32(p[8:])) != len(p) {
		return 0, nil, fmt.Errorf("invalid AnyKVM extension frame")
	}
	return p[5], p[HeaderSize:], nil
}
func Hello(kind byte, capabilities uint32, slots uint16) []byte {
	p := make([]byte, 12)
	le.PutUint16(p, Version)
	le.PutUint16(p[2:], Version)
	le.PutUint32(p[4:], capabilities)
	le.PutUint16(p[8:], slots)
	return Message(kind, p)
}
func ReadHello(p []byte) (uint32, uint16, error) {
	if len(p) != 12 || le.Uint16(p) > Version || le.Uint16(p[2:]) < Version || le.Uint16(p) > le.Uint16(p[2:]) || le.Uint16(p[10:]) != 0 || le.Uint16(p[8:]) > hid.MaxGamepads {
		return 0, 0, fmt.Errorf("unsupported AnyKVM extension hello")
	}
	capabilities, slots := le.Uint32(p[4:])&KnownCapabilities, le.Uint16(p[8:])
	if capabilities&Controllers != 0 && slots == 0 {
		return 0, 0, fmt.Errorf("controller capability requires slots")
	}
	if capabilities&Controllers == 0 {
		capabilities &^= Rumble
		slots = 0
	}
	return capabilities, slots, nil
}
func StateMessage(states [hid.MaxGamepads]hid.GamepadReport, slots uint16) []byte {
	p := make([]byte, 4+int(slots)*16)
	le.PutUint16(p, slots)
	for index := uint16(0); index < slots; index++ {
		g := states[index]
		b := p[4+int(index)*16:]
		b[0] = byte(index)
		if !g.Connected {
			continue
		}
		b[1], b[2], b[3] = 1, g.LT, g.RT
		le.PutUint32(b[4:], g.Buttons)
		for axis, v := range [...]int16{g.LX, g.LY, g.RX, g.RY} {
			le.PutUint16(b[8+axis*2:], uint16(v))
		}
	}
	return Message(Snapshot, p)
}
func ReadStates(p []byte, slots uint16) ([hid.MaxGamepads]hid.GamepadReport, error) {
	var out [hid.MaxGamepads]hid.GamepadReport
	if slots == 0 || slots > hid.MaxGamepads || len(p) != 4+int(slots)*16 || le.Uint16(p) != slots || le.Uint16(p[2:]) != 0 {
		return out, fmt.Errorf("invalid controller snapshot size")
	}
	for index := uint16(0); index < slots; index++ {
		b := p[4+int(index)*16:]
		if int(b[0]) != int(index) || b[1] > 1 {
			return out, fmt.Errorf("invalid controller snapshot slot")
		}
		g := hid.GamepadReport{Index: uint8(index), Connected: b[1] == 1}
		if g.Connected {
			g.Buttons = le.Uint32(b[4:])
			g.LT, g.RT = b[2], b[3]
			g.LX, g.LY, g.RX, g.RY = int16(le.Uint16(b[8:])), int16(le.Uint16(b[10:])), int16(le.Uint16(b[12:])), int16(le.Uint16(b[14:]))
		}
		out[index] = g
	}
	return out, nil
}
func VibrationMessage(v hid.GamepadVibration) []byte {
	p := make([]byte, 8)
	le.PutUint16(p, uint16(v.Index))
	le.PutUint16(p[2:], v.Left)
	le.PutUint16(p[4:], v.Right)
	return Message(Vibration, p)
}
func ReadVibration(p []byte, slots uint16) (hid.GamepadVibration, error) {
	if len(p) != 8 || le.Uint16(p) >= slots || le.Uint16(p[6:]) != 0 {
		return hid.GamepadVibration{}, fmt.Errorf("invalid vibration message")
	}
	return hid.GamepadVibration{Index: uint8(le.Uint16(p)), Left: le.Uint16(p[2:]), Right: le.Uint16(p[4:])}, nil
}
func CursorMessage(kind byte, id, value uint32) []byte {
	p := make([]byte, 8)
	le.PutUint32(p, id)
	le.PutUint32(p[4:], value)
	return Message(kind, p)
}
func ReadCursor(p []byte) (uint32, uint32, error) {
	if len(p) != 8 {
		return 0, 0, fmt.Errorf("invalid cursor message")
	}
	return le.Uint32(p), le.Uint32(p[4:]), nil
}

func VideoRequestMessage(id uint32, policy capture.VideoEncodingPolicy) []byte {
	p := make([]byte, 16)
	le.PutUint32(p, id)
	le.PutUint32(p[4:], uint32(policy.FPS))
	le.PutUint32(p[8:], uint32(policy.Bitrate))
	return Message(VideoRequest, p)
}
func ReadVideoRequest(p []byte) (uint32, capture.VideoEncodingPolicy, error) {
	if len(p) != 16 || le.Uint32(p[12:]) != 0 {
		return 0, capture.VideoEncodingPolicy{}, fmt.Errorf("invalid video request")
	}
	v := capture.VideoEncodingPolicy{FPS: int(le.Uint32(p[4:])), Bitrate: int(le.Uint32(p[8:]))}
	return le.Uint32(p), v, v.Validate()
}
func VideoResultMessage(id, status uint32, policy capture.VideoEncodingPolicy) []byte {
	p := make([]byte, 16)
	le.PutUint32(p, id)
	le.PutUint32(p[4:], status)
	le.PutUint32(p[8:], uint32(policy.FPS))
	le.PutUint32(p[12:], uint32(policy.Bitrate))
	return Message(VideoResult, p)
}
func ReadVideoResult(p []byte) (uint32, uint32, capture.VideoEncodingPolicy, error) {
	if len(p) != 16 || le.Uint32(p[4:]) > Failed {
		return 0, 0, capture.VideoEncodingPolicy{}, fmt.Errorf("invalid video result")
	}
	v := capture.VideoEncodingPolicy{FPS: int(le.Uint32(p[8:])), Bitrate: int(le.Uint32(p[12:]))}
	status := le.Uint32(p[4:])
	var err error
	if status == Applied {
		err = v.Validate()
	} else if v != (capture.VideoEncodingPolicy{}) {
		err = fmt.Errorf("failed video result contains an effective policy")
	}
	return le.Uint32(p), status, v, err
}
