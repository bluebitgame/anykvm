//go:build darwin && cgo

#include "native.h"
#include <AudioToolbox/AudioToolbox.h>
#include <stdio.h>
#include <stdlib.h>

struct ak_audio_codec {
    AudioCodec codec;
    float pcm[1920];
};

ak_audio_codec *ak_audio_codec_open(int duration, const char *directory, char *error, size_t capacity) {
    (void)directory;
    ak_audio_codec *s = calloc(1, sizeof(*s));
    if (!s) { snprintf(error, capacity, "AudioToolbox encoder allocation failed"); return NULL; }
    AudioComponentDescription description = {0};
    description.componentType = kAudioEncoderComponentType;
    description.componentSubType = kAudioFormatOpus;
    AudioComponent component = AudioComponentFindNext(NULL, &description);
    OSStatus status = component ? AudioComponentInstanceNew(component, &s->codec) : -1;
    AudioStreamBasicDescription input = {0}, output = {0};
    input.mSampleRate = output.mSampleRate = 48000;
    input.mFormatID = kAudioFormatLinearPCM;
    input.mFormatFlags = kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked;
    input.mBytesPerPacket = input.mBytesPerFrame = 8;
    input.mFramesPerPacket = 1;
    input.mChannelsPerFrame = output.mChannelsPerFrame = 2;
    input.mBitsPerChannel = 32;
    output.mFormatID = kAudioFormatOpus;
    output.mFramesPerPacket = (UInt32)duration * 48;
    UInt32 mode = kAudioCodecBitRateControlMode_Constant, rate = 128000;
    if (!status) status = AudioCodecSetProperty(s->codec, kAudioCodecPropertyBitRateControlMode, sizeof(mode), &mode);
    if (!status) status = AudioCodecSetProperty(s->codec, kAudioCodecPropertyCurrentTargetBitRate, sizeof(rate), &rate);
    if (!status) status = AudioCodecInitialize(s->codec, &input, &output, NULL, 0);
    UInt32 frames = 0, size = sizeof(frames);
    if (!status) status = AudioCodecGetProperty(s->codec, kAudioCodecPropertyPacketFrameSize, &size, &frames);
    if (!status && frames != output.mFramesPerPacket) status = -2;
    if (status) {
        snprintf(error, capacity, "AudioToolbox Opus initialization failed: %d", (int)status);
        ak_audio_codec_close(s); return NULL;
    }
    return s;
}

int ak_audio_codec_encode(ak_audio_codec *s, const int16_t *pcm, int frames,
        uint8_t *packet, int capacity_bytes, char *error, size_t capacity) {
    for (int i = 0; i < frames * 2; i++) s->pcm[i] = pcm[i] / 32768.0f;
    UInt32 bytes = (UInt32)frames * 8, accepted_frames = (UInt32)frames;
    OSStatus status = AudioCodecAppendInputData(s->codec, s->pcm, &bytes, &accepted_frames, NULL);
    if (!status && (bytes != (UInt32)frames * 8 || accepted_frames != (UInt32)frames)) status = -3;
    UInt32 count = 1, result = 0, size = (UInt32)capacity_bytes;
    AudioStreamPacketDescription description = {0};
    if (!status) status = AudioCodecProduceOutputPackets(s->codec, packet, &size, &count, &description, &result);
    if (!status && result == kAudioCodecProduceOutputPacketFailure) status = -4;
    if (status) { snprintf(error, capacity, "AudioToolbox Opus encoding failed: %d", (int)status); return -1; }
    return count ? (int)size : 0;
}

void ak_audio_codec_close(ak_audio_codec *s) {
    if (!s) return;
    if (s->codec) { AudioCodecUninitialize(s->codec); AudioComponentInstanceDispose(s->codec); }
    free(s);
}
