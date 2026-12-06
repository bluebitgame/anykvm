package desktopipc

import "anykvm/internal/framebuf"

// Release remains available after CloseVideo: a queued consumer can still own
// a snapshot from the departing capture device. Connection shutdown reclaims
// all remaining leases after net/rpc finishes its handlers.
func (w *Worker) ReleaseVideoSurface(q ReleaseVideoSurfaceRequest, r *bool) error {
	w.mu.Lock()
	v := w.videos[q.ID]
	w.mu.Unlock()
	if v == nil {
		return nil
	}
	v.mu.Lock()
	owner := v.surfaces[q.Lease]
	delete(v.surfaces, q.Lease)
	v.mu.Unlock()
	owner.Release()
	*r = owner != nil
	return nil
}

func (w *Worker) Close() error {
	w.mu.Lock()
	var videos, audios []uint64
	for id := range w.videos {
		videos = append(videos, id)
	}
	for id := range w.audios {
		audios = append(audios, id)
	}
	w.mu.Unlock()
	for _, id := range videos {
		var closed bool
		_ = w.CloseVideo(id, &closed)
		w.mu.Lock()
		v := w.videos[id]
		w.mu.Unlock()
		v.mu.Lock()
		var owners []*framebuf.Buffer
		for lease, owner := range v.surfaces {
			owners = append(owners, owner)
			delete(v.surfaces, lease)
		}
		v.mu.Unlock()
		for _, owner := range owners {
			owner.Release()
		}
	}
	for _, id := range audios {
		var closed bool
		_ = w.CloseAudio(id, &closed)
	}
	w.desktopMu.Lock()
	var desktops []uint64
	for id := range w.desktops {
		desktops = append(desktops, id)
	}
	w.desktopMu.Unlock()
	for _, id := range desktops {
		var restored bool
		if err := w.RestoreDesktop(DesktopRequest{ID: id, Release: true}, &restored); err != nil {
			return err
		}
	}
	return nil
}
