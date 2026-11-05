package main

/*
#cgo LDFLAGS: -framework CoreVideo -framework CoreFoundation
#include <CoreVideo/CoreVideo.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdint.h>
static uintptr_t make_pixels(int seed) {
 CFMutableDictionaryRef attrs=CFDictionaryCreateMutable(NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFDictionaryRef empty=CFDictionaryCreate(NULL,NULL,NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFDictionarySetValue(attrs,kCVPixelBufferIOSurfacePropertiesKey,empty);
 CFDictionarySetValue(attrs,kCVPixelBufferMetalCompatibilityKey,kCFBooleanTrue);
 CVPixelBufferRef buffer=NULL;
 CVReturn status=CVPixelBufferCreate(NULL,65,67,kCVPixelFormatType_32BGRA,attrs,&buffer);
 CFRelease(empty);CFRelease(attrs);
 if(status!=kCVReturnSuccess)return 0;
 CVPixelBufferLockBaseAddress(buffer,0);
 uint8_t *pixels=CVPixelBufferGetBaseAddress(buffer);size_t pitch=CVPixelBufferGetBytesPerRow(buffer);
 for(int y=0;y<67;y++)for(int x=0;x<65;x++){
 uint8_t *p=pixels+y*pitch+x*4;
 p[0]=(x*17+y*3+seed)&255;p[1]=(x*7+y*11+seed)&255;p[2]=(x*31+y*13+seed)&255;p[3]=255;
 }
 CVPixelBufferUnlockBaseAddress(buffer,0);
 return (uintptr_t)buffer;
}
static void release_pixels(uintptr_t buffer){CVPixelBufferRelease((CVPixelBufferRef)buffer);}
*/
import "C"
import (
	"anykvm/internal/gpuconv"
	"bytes"
	"runtime"
)

func main() {
	for _, planar := range []bool{false, true} {
		p, err := gpuconv.NewFramePreprocessor()
		if err != nil {
			panic(err)
		}
		submit := func(seed int) gpuconv.PreparedFrame {
			handle := C.make_pixels(C.int(seed))
			if handle == 0 {
				panic("pixel buffer allocation failed")
			}
			task, err := p.Submit(&gpuconv.Surface{PixelBuffer: uintptr(handle), Width: 65, Height: 67}, 65, 67, true, nil, gpuconv.FramePreparationOptions{Planar420: planar})
			C.release_pixels(handle)
			if err != nil {
				panic(err)
			}
			frame, err := task.Wait()
			if err != nil {
				panic(err)
			}
			return frame
		}
		first := submit(1)
		if len(first.Passes[0].Pixels) == 0 {
			panic("missing tile pixels")
		}
		for _, dimensions := range [][2]int{{64, 64}, {66, 67}} {
			if _, err := p.Submit(nil, dimensions[0], dimensions[1], false, nil, gpuconv.FramePreparationOptions{}); err == nil {
				panic("idle frame accepted mismatched geometry")
			}
		}
		idle, err := p.Submit(nil, 65, 67, false, nil, gpuconv.FramePreparationOptions{Planar420: planar})
		if err != nil {
			panic(err)
		}
		frame, err := idle.Wait()
		if err != nil {
			panic(err)
		}
		frame.Release()
		expected := bytes.Clone(first.Passes[0].Pixels)
		for i := 2; i < 5; i++ {
			next := submit(i)
			next.Release()
		}
		p.Close()
		runtime.GC()
		if !bytes.Equal(first.Passes[0].Pixels, expected) {
			panic("pixels changed after job reuse or preprocessor close")
		}
		first.Release()
		first.Release()
	}
}
