//go:build darwin && cgo

package opuscodec

/*
#cgo LDFLAGS: -framework AudioToolbox
#include <AudioToolbox/AudioToolbox.h>
typedef struct { const void *data; UInt32 size, frames; AudioStreamPacketDescription packet; } ak_opus_input;
static OSStatus ak_opus_read(AudioConverterRef c, UInt32 *packets, AudioBufferList *buffers,
 AudioStreamPacketDescription **description, void *context) {
 ak_opus_input *in=context;
 if(!in->size) { *packets=0; return 1; }
 *packets=1; buffers->mNumberBuffers=1;
 buffers->mBuffers[0]=(AudioBuffer){2,in->size,(void*)in->data};
 in->packet=(AudioStreamPacketDescription){0,in->frames,in->size};
 if(description) *description=&in->packet;
 in->size=0; return noErr;
}
static OSStatus ak_opus_decoder(AudioConverterRef *decoder) {
 AudioStreamBasicDescription in={0},out={0};
 in.mSampleRate=48000; in.mFormatID=kAudioFormatOpus; in.mChannelsPerFrame=2;
 out.mSampleRate=48000; out.mFormatID=kAudioFormatLinearPCM;
 out.mFormatFlags=kAudioFormatFlagIsSignedInteger|kAudioFormatFlagIsPacked;
 out.mFramesPerPacket=1; out.mChannelsPerFrame=2; out.mBitsPerChannel=16;
 out.mBytesPerFrame=out.mBytesPerPacket=4;
 return AudioConverterNew(&in,&out,decoder);
}
static OSStatus ak_opus_decode(AudioConverterRef decoder,const void *data,UInt32 size,UInt32 samples,void *out,UInt32 *outSize) {
 ak_opus_input in={data,size,samples,{0}};
 AudioBufferList buffers={1,{{2,*outSize,out}}}; UInt32 frames=*outSize/4;
 OSStatus status=AudioConverterFillComplexBuffer(decoder,ak_opus_read,&in,&frames,&buffers,NULL);
 *outSize=buffers.mBuffers[0].mDataByteSize; return status==1?noErr:status;
}
*/
import "C"
import (
	"fmt"
	"io"
	"sync"
	"unsafe"
)

type appleDecoder struct {
	mu        sync.Mutex
	converter C.AudioConverterRef
}

func NewDecoder() (Decoder, error) {
	d := &appleDecoder{}
	if s := C.ak_opus_decoder(&d.converter); s != 0 {
		return nil, fmt.Errorf("AudioToolbox Opus decoder: %d", int(s))
	}
	return d, nil
}
func (d *appleDecoder) Decode(p []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.converter == nil {
		return nil, io.ErrClosedPipe
	}
	frames := Samples(p)
	if frames == 0 {
		return nil, fmt.Errorf("invalid Opus packet")
	}
	pcm := make([]byte, 5760*4)
	n := C.UInt32(len(pcm))
	if s := C.ak_opus_decode(d.converter, unsafe.Pointer(&p[0]), C.UInt32(len(p)), C.UInt32(frames), unsafe.Pointer(&pcm[0]), &n); s != 0 {
		return nil, fmt.Errorf("AudioToolbox Opus decode: %d", int(s))
	}
	return pcm[:int(n)], nil
}
func (d *appleDecoder) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.converter != nil {
		C.AudioConverterDispose(d.converter)
		d.converter = nil
	}
}
