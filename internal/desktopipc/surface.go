package desktopipc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"fmt"
	"net/rpc"
	"time"
)

// VideoSurface contains a DXGI shared-resource identifier, never a COM pointer.
// The producer retains the immutable snapshot until its issuing connection
// releases Lease. Legacy DXGI identifiers are not NT handles; neither
// DuplicateHandle nor CloseHandle applies to those legacy identifiers.
type VideoSurface struct {
	CaptureStream, CaptureSequence uint64
	Lease, Handle, AdapterLUID     uint64
	Width, Height, Rotation        int
	NV12                           bool
	NTHandle                       bool
}
type ReleaseVideoSurfaceRequest struct{ ID, Lease uint64 }

func releaseVideoSurface(c *rpc.Client, id, lease uint64) {
	if c != nil && lease != 0 {
		var released bool
		// Never redirect a late release to a replacement worker.
		c.Go("Desktop.ReleaseVideoSurface", ReleaseVideoSurfaceRequest{id, lease}, &released, make(chan *rpc.Call, 1))
	}
}
func remoteVideoFrame(reply VideoReply, c *rpc.Client, id uint64, wantSurface bool, peerPID ...uint32) (*capture.Frame, error) {
	f := &capture.Frame{Encoder: reply.Encoder, Data: reply.Data, Format: reply.Format, Width: reply.Width, Height: reply.Height, Rotation: reply.Rotation, SourceWidth: reply.SourceWidth, SourceHeight: reply.SourceHeight, ContentRect: reply.ContentRect, PixFmt: reply.PixFmt, CapturedAt: time.Now()}
	if !reply.CapturedAt.IsZero() {
		f.CapturedAt = reply.CapturedAt
	}
	f.PresentationPTS = reply.PresentationPTS
	f.Timing = reply.Timing
	if reply.Surface == nil {
		if len(f.Data) != 0 {
			f.Buffer = framebuf.New(f.Data, nil)
		}
		return f, nil
	}
	d := reply.Surface
	s := &gpuconv.Surface{CaptureStream: d.CaptureStream, CaptureSequence: d.CaptureSequence, Width: d.Width, Height: d.Height, Rotation: d.Rotation, NV12: d.NV12, SharedTexture: uintptr(d.Handle), SharedNTHandle: d.NTHandle, AdapterLUID: d.AdapterLUID}
	if reply.Damage != nil && reply.Damage.DXGI && (s.CaptureStream != reply.Damage.Stream || s.CaptureSequence != reply.Damage.Sequence || s.CaptureSequence == 0) {
		releaseVideoSurface(c, id, d.Lease)
		return nil, fmt.Errorf("DXGI snapshot/metadata frame mismatch: image=%d/%d damage=%d/%d", s.CaptureStream, s.CaptureSequence, reply.Damage.Stream, reply.Damage.Sequence)
	}
	if !wantSurface || reply.Format != capture.FormatSurface || len(reply.Data) != 0 || d.Lease == 0 || uint64(uintptr(d.Handle)) != d.Handle || s.Validate() != nil || reply.Width < 1 || reply.Height < 1 || reply.Width > 8192 || reply.Height > 8192 {
		releaseVideoSurface(c, id, d.Lease)
		return nil, fmt.Errorf("invalid desktop GPU snapshot reply")
	}
	closeHandle := func() {}
	if d.NTHandle {
		if len(peerPID) != 1 || peerPID[0] == 0 {
			releaseVideoSurface(c, id, d.Lease)
			return nil, fmt.Errorf("NT GPU snapshot has no supervised producer process")
		}
		var err error
		s.SharedTexture, closeHandle, err = duplicateVideoHandle(peerPID[0], uintptr(d.Handle))
		if err != nil {
			releaseVideoSurface(c, id, d.Lease)
			return nil, err
		}
	}
	f.Surface = s
	f.Buffer = framebuf.New(nil, func() { closeHandle(); releaseVideoSurface(c, id, d.Lease) })
	return f, nil
}
