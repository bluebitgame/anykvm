package gamestream

// ValidateTargets checks the names and stable IDs before saving a catalog.
func ValidateTargets(names []string) error {
	_, err := targetApps(names)
	return err
}

// UpdateTargets updates discovery for future launches while leaving the current
// stream's app ID, input and audio snapshot intact.
func (s *Server) UpdateTargets(names, platforms []string, audio []bool) error {
	apps, err := targetApps(names)
	if err != nil {
		return err
	}
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	s.targetsMu.Lock()
	defer s.targetsMu.Unlock()
	s.apps = apps
	s.cfg.Machines = append([]string(nil), names...)
	s.cfg.MachinePlatforms = append([]string(nil), platforms...)
	s.cfg.MachineAudio = append([]bool(nil), audio...)
	return nil
}

func (s *Server) targetSnapshot() ([]app, []string, []bool) {
	s.targetsMu.RLock()
	defer s.targetsMu.RUnlock()
	return s.apps, s.cfg.MachinePlatforms, s.cfg.MachineAudio
}
