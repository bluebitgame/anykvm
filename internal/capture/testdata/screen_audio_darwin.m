#import "../screen_darwin.m"
#include <assert.h>

// Synthetic CoreMedia samples only: no display/audio capture or permissions.
static void check(BOOL planar) {
 BKScreen *s = [BKScreen new]; s->audioEnabled = YES;
 AudioStreamBasicDescription f = {0};
 f.mSampleRate = 48000; f.mFormatID = kAudioFormatLinearPCM;
 f.mFormatFlags = kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked | (planar ? kAudioFormatFlagIsNonInterleaved : 0);
 f.mChannelsPerFrame = 2; f.mBitsPerChannel = 32; f.mFramesPerPacket = 1;
 f.mBytesPerFrame = f.mBytesPerPacket = planar ? 4 : 8;
 CMAudioFormatDescriptionRef desc = NULL;
 assert(CMAudioFormatDescriptionCreate(NULL, &f, 0, NULL, 0, NULL, NULL, &desc) == noErr);
 float interleaved[] = {.25f, -.25f, .5f, -.5f};
 float planes[] = {.25f, .5f, -.25f, -.5f};
 CMBlockBufferRef block = NULL;
 assert(CMBlockBufferCreateWithMemoryBlock(NULL, NULL, sizeof(planes), NULL, NULL, 0, sizeof(planes), 0, &block) == noErr);
 assert(CMBlockBufferReplaceDataBytes(planar ? planes : interleaved, block, 0, sizeof(planes)) == noErr);
 CMSampleBufferRef sample = NULL;
 assert(CMAudioSampleBufferCreateReadyWithPacketDescriptions(NULL, block, desc, 2, CMTimeMake(10000000, 10000000), NULL, &sample) == noErr);
 bk_screen_buffer_audio(s, sample);
 float out[4] = {0}; char error[512]; uint64_t epoch,age; int64_t pts;
 assert(bk_screen_audio_read(s, out, 8, &epoch, &age, &pts, error, sizeof(error)) == 8);
 assert(memcmp(out, interleaved, 8) == 0); assert(pts == 0 && age != UINT64_MAX);
 uint64_t firstEpoch = epoch;
 assert(bk_screen_audio_read(s, out, 8, &epoch, &age, &pts, error, sizeof(error)) == 8);
 assert(memcmp(out, interleaved + 2, 8) == 0 && pts == 20 && epoch == firstEpoch);
 assert(bk_screen_audio_read(s, out, sizeof(out), &epoch, &age, &pts, error, sizeof(error)) == 0);
 for (int i = 0; i < 3010; i++) {
  CMSampleBufferRef next = NULL;
  assert(CMAudioSampleBufferCreateReadyWithPacketDescriptions(NULL, block, desc, 2, CMTimeMake(48000 + 2 * i, 48000), NULL, &next) == noErr);
  bk_screen_buffer_audio(s, next);
  CFRelease(next);
 }
 assert(s->audio.count == 38400 && s->audio.count % 8 == 0);
 assert(bk_screen_audio_read(s, out, 8, &epoch, &age, &pts, error, sizeof(error)) == 8);
 assert(epoch > firstEpoch && pts == 1220 * 1000000LL / 48000 && age != UINT64_MAX);
 CFRelease(sample); CFRelease(block); CFRelease(desc);
 [s shutdown];
 assert(bk_screen_audio_read(s, out, sizeof(out), &epoch, &age, &pts, error, sizeof(error)) < 0);
 [s release];
}
int main(void) { @autoreleasepool { check(NO); check(YES); puts("native planar/interleaved PCM and bounded queue passed"); } return 0; }
