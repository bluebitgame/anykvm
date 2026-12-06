package desktopipc

import (
	"anykvm/internal/jpegcodec"
	"image"
	"net/rpc"
)

// cloneDamage detaches the reply from capture leases before net/rpc encodes it.
func cloneDamage(d *jpegcodec.DesktopDamage) *jpegcodec.DesktopDamage {
	if d == nil {
		return nil
	}
	out := *d
	if d.Window != nil {
		window := *d.Window
		out.Window = &window
	}
	if d.Copy != nil {
		copy := *d.Copy
		out.Copy = &copy
	}
	out.Rects = append([]image.Rectangle(nil), d.Rects...)

	return &out
}

// mapDamage is called under routeMu. A new RPC connection, capture device, or
// source epoch must never continue another worker's comparison baseline.
func (d *Device) mapDamage(in *jpegcodec.DesktopDamage, client *rpc.Client, id uint64) *jpegcodec.DesktopDamage {
	if in == nil || in.Stream == 0 {
		d.damageStream = 0
		return nil
	}
	if d.damageStream == 0 || d.damageClient != client || d.damageDevice != id || d.damageSource != in.Stream {
		d.damageClient, d.damageDevice, d.damageSource = client, id, in.Stream
		d.damageStream = damageStreams.Add(1)
	}
	out := *in
	out.Stream = d.damageStream
	return &out
}
