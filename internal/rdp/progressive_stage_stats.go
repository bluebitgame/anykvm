package rdp

import (
	"fmt"
	"strings"
)

// Host wall times overlap (for example readback is part of completion); do not
// add these values or interpret them as GPU execution time.
type progressiveStageStats struct {
	count     uint64
	sum, peak [9]uint64
}

func (s *progressiveStageStats) observe(p progressivePlannedFrame) {
	if p.submitNS == 0 && p.planWaitNS == 0 {
		return
	}
	s.count++
	values := [9]uint64{p.submitNS, p.planWaitNS, p.compareMapNS, p.exportSubmitNS, p.completionNS, p.readbackNS, p.cpuQueueNS, p.cpuAnalyzeNS, p.cpuOutputNS}
	for i, v := range values {
		s.sum[i] += v
		s.peak[i] = max(s.peak[i], v)
	}
}

func (s *progressiveStageStats) status() string {
	var b strings.Builder
	fmt.Fprintf(&b, "frames=%d", s.count)
	if s.count == 0 {
		return b.String()
	}
	for i, name := range []string{"submit", "plan_wait", "compare_map", "export_submit", "completion", "readback", "cpu_queue", "cpu_analyze", "cpu_output"} {
		fmt.Fprintf(&b, " %s_ms=%.3f/%.3f", name, float64(s.sum[i])/float64(s.count)/1e6, float64(s.peak[i])/1e6)
	}
	b.WriteString(" (mean/max; overlapping host wall times)")
	return b.String()
}
