package desktopipc

import "anykvm/internal/capture"

func (w *Worker) SelectDesktop(q SelectDesktopRequest, r *SelectDesktopReply) error {
	w.desktopMu.Lock()
	defer w.desktopMu.Unlock()
	if w.desktops == nil {
		w.desktops = make(map[uint64]*workerDesktop)
	}
	entry := w.desktops[q.ID]
	created := false
	if entry == nil {
		entry = &workerDesktop{device: capture.NewDevice(q.Source)}
		w.desktops[q.ID] = entry
		created = true
	}
	d := entry.device
	if selector, ok := d.(capture.DesktopSelector); ok {
		if err := selector.SelectDesktop(); err != nil {
			if created {
				delete(w.desktops, q.ID)
			}
			return err
		}
	}
	r.Virtual = capture.IsVirtualDesktop(d)
	if named, ok := d.(interface{ SelectedDisplayName() string }); ok {
		r.Display = named.SelectedDisplayName()
	}
	return nil
}

func (w *Worker) ListScreens(_ bool, r *ListScreensReply) error {
	r.Screens = capture.ListScreens()
	r.Known, r.HasPhysical = capture.LocalScreenAvailability()
	r.VirtualAvailable = capture.VirtualDisplayAvailable()
	return nil
}

func (w *Worker) RestoreDesktop(q DesktopRequest, r *bool) error {
	w.desktopMu.Lock()
	defer w.desktopMu.Unlock()
	entry := w.desktops[q.ID]
	if entry == nil {
		return nil
	}
	d := entry.device
	if !q.Release {
		if restorer, ok := d.(capture.DesktopTopologyRestorer); ok {
			return restorer.RestoreDesktopTopology()
		}
		return nil
	}
	if desktop, ok := d.(capture.DesktopConfigurer); ok {
		if err := desktop.RestoreDesktopSize(); err != nil {
			return err
		}
	}
	delete(w.desktops, q.ID)
	if input, ok := w.input.(interface{ SetDisplayID(uint32) }); ok {
		input.SetDisplayID(0)
	}
	*r = true
	return nil
}
