package rdp

// WAVE tags match FreeRDP's include/freerdp/codec/audio.h.
const (
	waveFormatPCM   = 0x0001
	waveFormatOpus  = 0x704f
	waveFormatAACMS = 0xa106
)

func opusAudioFormat() []byte {
	// FreeRDP stereo Opus: 128 kbit/s, decoded sample alignment/precision,
	// no OpusHead, Ogg container or private extra format data.
	return join(u16(waveFormatOpus), u16(2), u32(48000), u32(16000), u16(4), u16(16), u16(0))
}

func isStereoOpusFormat(f []byte) bool {
	return len(f) == 18 && le.Uint16(f) == waveFormatOpus && le.Uint16(f[2:]) == 2 &&
		le.Uint32(f[4:]) == 48000 && le.Uint32(f[8:]) > 0 && le.Uint32(f[8:]) <= 64000 &&
		le.Uint16(f[12:]) == 4 && le.Uint16(f[14:]) == 16 && le.Uint16(f[16:]) == 0
}
