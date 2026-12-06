package desktopipc

import "anykvm/internal/capture"

func (w *Worker) RestoreDesktop(q DesktopRequest, r *bool) error {
	w.desktopMu.Lock()
	defer w.desktopMu.Unlock()
	d := w.desktops[q.ID]
	if d == nil {
		return nil
	}
	if !q.Release {
		return d.(capture.DesktopTopologyRestorer).RestoreDesktopTopology()
	}
	if err := d.(capture.DesktopConfigurer).RestoreDesktopSize(); err != nil {
		return err
	}
	delete(w.desktops, q.ID)
	if input, ok := w.input.(interface{ SetDisplayID(uint32) }); ok {
		input.SetDisplayID(0)
	}
	*r = true
	return nil
}
