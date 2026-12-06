//go:build windows && cgo

package hid

/*
#undef WINVER
#define WINVER 0x0A00
#undef _WIN32_WINNT
#define _WIN32_WINNT 0x0A00
#include <windows.h>
#include <math.h>
typedef HANDLE (WINAPI *ak_create_pointer_fn)(POINTER_INPUT_TYPE, ULONG, POINTER_FEEDBACK_MODE);
typedef BOOL (WINAPI *ak_inject_pointer_fn)(HANDLE, const POINTER_TYPE_INFO*, UINT32);
typedef VOID (WINAPI *ak_destroy_pointer_fn)(HANDLE);
static int ak_pointer_available(void) {
 HMODULE u=GetModuleHandleW(L"user32.dll");
 return GetProcAddress(u,"CreateSyntheticPointerDevice") && GetProcAddress(u,"InjectSyntheticPointerInput") && GetProcAddress(u,"DestroySyntheticPointerDevice");
}
static HANDLE ak_pointer_create(int pen) {
 ak_create_pointer_fn fn=(ak_create_pointer_fn)GetProcAddress(GetModuleHandleW(L"user32.dll"),"CreateSyntheticPointerDevice");
 return fn ? fn(pen?PT_PEN:PT_TOUCH,pen?1:32,POINTER_FEEDBACK_NONE) : NULL;
}
static void ak_pointer_destroy(HANDLE device) {
 ak_destroy_pointer_fn fn=(ak_destroy_pointer_fn)GetProcAddress(GetModuleHandleW(L"user32.dll"),"DestroySyntheticPointerDevice");
 if(fn && device) fn(device);
}
typedef struct { unsigned int id,event,held,tool,buttons,rotation,tilt; float x,y,pressure,major,minor; } ak_pointer_record;
static int ak_pointer_inject(HANDLE device,int pen,unsigned int display,const ak_pointer_record* records,int count) {
 ak_inject_pointer_fn fn=(ak_inject_pointer_fn)GetProcAddress(GetModuleHandleW(L"user32.dll"),"InjectSyntheticPointerInput");
 if(!fn || !device || count<1 || count>32) return 0;
 int left=0,top=0,width=GetSystemMetrics(SM_CXSCREEN),height=GetSystemMetrics(SM_CYSCREEN);
 if(display) {
  WCHAR name[CCHDEVICENAME]; wsprintfW(name,L"\\\\.\\DISPLAY%u",display);
  DEVMODEW mode={0};mode.dmSize=sizeof(mode);
  if(!EnumDisplaySettingsExW(name,ENUM_CURRENT_SETTINGS,&mode,0)) return 0;
  left=mode.dmPosition.x;top=mode.dmPosition.y;width=mode.dmPelsWidth;height=mode.dmPelsHeight;
 }
 POINTER_TYPE_INFO info[32]={0};
 for(int n=0;n<count;n++) {
  const ak_pointer_record* r=&records[n];info[n].type=pen?PT_PEN:PT_TOUCH;
  POINTER_INFO* p=pen?&info[n].penInfo.pointerInfo:&info[n].touchInfo.pointerInfo;
  p->pointerType=info[n].type;p->pointerId=r->id+1;p->ptPixelLocation.x=left+(int)lround(r->x*(width-1));p->ptPixelLocation.y=top+(int)lround(r->y*(height-1));
  p->pointerFlags=POINTER_FLAG_INRANGE;
  switch(r->event) {
   case 1:p->pointerFlags|=POINTER_FLAG_DOWN|POINTER_FLAG_INCONTACT;break;
   case 2:p->pointerFlags|=POINTER_FLAG_UP;break;
   case 4:p->pointerFlags=POINTER_FLAG_CANCELED|(r->held?POINTER_FLAG_UP:POINTER_FLAG_UPDATE);break;
   case 6:p->pointerFlags=POINTER_FLAG_UPDATE;break;
   default:p->pointerFlags|=POINTER_FLAG_UPDATE|(r->held?POINTER_FLAG_INCONTACT:0);break;
  }
  if(pen) {
   POINTER_PEN_INFO* v=&info[n].penInfo;v->penMask=PEN_MASK_PRESSURE;v->pressure=(UINT32)lround(r->pressure*1024);
   if(r->buttons&1) v->penFlags|=PEN_FLAG_BARREL;
   if(r->tool==2) v->penFlags|=PEN_FLAG_ERASER|PEN_FLAG_INVERTED;
   if(r->rotation!=65535) {v->penMask|=PEN_MASK_ROTATION;v->rotation=r->rotation%360;}
   if(r->tilt!=255) {double angle=(r->rotation==65535?0:r->rotation)*3.141592653589793/180;v->penMask|=PEN_MASK_TILT_X|PEN_MASK_TILT_Y;v->tiltX=(INT32)lround(sin(angle)*r->tilt);v->tiltY=(INT32)lround(cos(angle)*r->tilt);}
  } else {
   POINTER_TOUCH_INFO* v=&info[n].touchInfo;v->touchMask=TOUCH_MASK_CONTACTAREA|TOUCH_MASK_PRESSURE;
   int rx=(int)lround(r->major*width/2),ry=(int)lround(r->minor*height/2);
   v->rcContact=(RECT){p->ptPixelLocation.x-rx,p->ptPixelLocation.y-ry,p->ptPixelLocation.x+rx+1,p->ptPixelLocation.y+ry+1};
   v->pressure=(UINT32)lround(r->pressure*1024);
   if(r->rotation!=65535) {v->touchMask|=TOUCH_MASK_ORIENTATION;v->orientation=r->rotation%360;}
  }
 }
 return fn(device,info,count)!=0;
}
*/
import "C"
import (
	"encoding/binary"
	"fmt"
	"math"
)

type windowsPointer struct {
	ids        map[uint32]uint32
	touch, pen C.HANDLE
	contacts   map[uint32]ExtendedInput
	penEvent   *ExtendedInput
	held       map[uint32]bool
	penHeld    bool
}

func LocalExtendedInputCapabilities() uint32 {
	if C.ak_pointer_available() != 0 {
		return CapPointer
	}
	return 0
}
func (d *localWindowsHID) ExtendedInputCapabilities() uint32 { return LocalExtendedInputCapabilities() }
func pointerRecord(e ExtendedInput, id uint32, held bool) C.ak_pointer_record {
	p := e.Data
	r := C.ak_pointer_record{id: C.uint(id), event: C.uint(p[0])}
	if held {
		r.held = 1
	}
	f := func(off int) C.float { return C.float(math.Float32frombits(binary.LittleEndian.Uint32(p[off:]))) }
	if e.Kind == InputTouch {
		r.x, r.y, r.pressure, r.major, r.minor = f(8), f(12), f(16), f(20), f(24)
		r.rotation = C.uint(binary.LittleEndian.Uint16(p[2:]))
	} else {
		r.x, r.y, r.pressure, r.major, r.minor = f(4), f(8), f(12), f(20), f(24)
		r.rotation = C.uint(binary.LittleEndian.Uint16(p[16:]))
		r.tilt = C.uint(p[18])
		r.tool = C.uint(p[1])
		r.buttons = C.uint(p[2])
	}
	return r
}
func (d *localWindowsHID) SendExtendedInput(e ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if e.Capability()&CapPointer == 0 {
		return ErrExtendedInputUnsupported
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("Windows input closed")
	}
	return d.injectPointer(e)
}
func (d *localWindowsHID) injectPointer(e ExtendedInput) error {
	s := &d.pointer
	pen := e.Kind == InputPen
	if e.Data[0] == 7 {
		caps := uint32(CapTouch)
		if pen {
			caps = CapPen
		}
		return d.resetPointer(caps)
	}
	id := uint32(0)
	if !pen {
		id = binary.LittleEndian.Uint32(e.Data[4:])
	}
	if s.contacts == nil {
		s.contacts = make(map[uint32]ExtendedInput)
		s.held = make(map[uint32]bool)
		s.ids = make(map[uint32]uint32)
	}
	previous, exists := s.contacts[id]
	held := s.held[id]
	if pen {
		exists = s.penEvent != nil
		if exists {
			previous = *s.penEvent
		}
		held = s.penHeld
	}
	if !exists && (e.Data[0] == 2 || e.Data[0] == 4 || e.Data[0] == 6) {
		return nil
	}
	if e.Data[0] == 5 {
		if !exists {
			return nil
		}
		next := previous.Clone()
		next.Data[0] = 5
		next.Data[1], next.Data[2] = e.Data[1], e.Data[2]
		e = next
	}
	if e.Data[0] == 4 {
		next := previous.Clone()
		next.Data[0] = 4
		e = next
	}
	if !pen && !exists && len(s.contacts) >= 32 {
		return fmt.Errorf("Windows touch contact limit reached")
	}
	if !pen && !exists {
		for candidate := uint32(0); candidate < 32; candidate++ {
			used := false
			for _, v := range s.ids {
				used = used || v == candidate
			}
			if !used {
				s.ids[id] = candidate
				break
			}
		}
	}
	device := &s.touch
	ptype := 0
	if pen {
		device = &s.pen
		ptype = 1
	}
	if *device == nil {
		*device = C.ak_pointer_create(C.int(ptype))
		if *device == nil {
			if !pen && !exists {
				delete(s.ids, id)
			}
			return fmt.Errorf("Windows synthetic pointer creation failed")
		}
	}
	var records [32]C.ak_pointer_record
	n := 0
	if !pen {
		for key, p := range s.contacts {
			if key == id {
				continue
			}
			p = p.Clone()
			p.Data[0] = 3
			records[n] = pointerRecord(p, s.ids[key], s.held[key])
			n++
		}
	}
	wireID := uint32(0)
	if !pen {
		wireID = s.ids[id]
	}
	records[n] = pointerRecord(e, wireID, held)
	n++
	if C.ak_pointer_inject(*device, C.int(ptype), C.uint(d.displayID), &records[0], C.int(n)) == 0 {
		if !pen && !exists {
			delete(s.ids, id)
		}
		return fmt.Errorf("Windows pointer injection failed")
	}
	end := e.Data[0] == 2 || e.Data[0] == 4 || e.Data[0] == 6
	if e.Data[0] == 1 {
		held = true
	}
	if end {
		held = false
	}
	if pen {
		s.penHeld = held
		if end {
			s.penEvent = nil
		} else {
			copy := e.Clone()
			s.penEvent = &copy
		}
	} else {
		if end {
			delete(s.contacts, id)
			delete(s.held, id)
			delete(s.ids, id)
		} else {
			s.contacts[id] = e.Clone()
			s.held[id] = held
		}
	}
	return nil
}
func (d *localWindowsHID) ResetExtendedInput(caps uint32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.resetPointer(caps)
}
func (d *localWindowsHID) resetPointer(caps uint32) error {
	s := &d.pointer
	var first error
	if caps&CapTouch != 0 {
		for _, e := range s.contacts {
			e = e.Clone()
			e.Data[0] = 4
			if err := d.injectPointer(e); first == nil {
				first = err
			}
		}
		clear(s.contacts)
		clear(s.held)
		clear(s.ids)
		C.ak_pointer_destroy(s.touch)
		s.touch = nil
	}
	if caps&CapPen != 0 {
		if s.penEvent != nil {
			e := s.penEvent.Clone()
			e.Data[0] = 4
			if err := d.injectPointer(e); first == nil {
				first = err
			}
		}
		s.penEvent = nil
		s.penHeld = false
		C.ak_pointer_destroy(s.pen)
		s.pen = nil
	}
	return first
}
