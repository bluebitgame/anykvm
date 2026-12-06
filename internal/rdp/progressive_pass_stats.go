package rdp

import "fmt"

// Counters come from reduced metadata; no pixel reads or per-tile logging.
type progressivePassStats struct {
	copyReferenceMisses                                     uint64
	trustedCopies                                           uint64
	comparisonTotal, comparisonCandidates, comparisonActual uint64
	attempted, success                                      [2]uint64
	dualAttempted, dualSuccess                              [2]uint64
	grayFirst                                               uint64
	grayEncoded                                             uint64
}

func (s *progressivePassStats) observe(p progressivePlannedFrame) {
	s.copyReferenceMisses += uint64(p.copyReferenceMisses)
	s.trustedCopies += uint64(p.trustedCopies)
	s.comparisonTotal += uint64(p.comparison.Total)
	s.comparisonCandidates += uint64(p.comparison.Candidates)
	s.comparisonActual += uint64(p.comparison.Actual)
	s.grayFirst += uint64(p.grayFirst)
	s.grayEncoded += uint64(p.grayEncoded)
	for i := 0; i < 2; i++ {
		s.attempted[i] += uint64(p.passNonSolid[i])
		s.success[i] += uint64(p.passSuccess[i])
		s.dualAttempted[i] += uint64(p.dualPassNonSolid[i])
		s.dualSuccess[i] += uint64(p.dualPassSuccess[i])
	}
}
func progressiveRatio(n, d uint64) string {
	if d == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.2f%%", 100*float64(n)/float64(d))
}
func (s *progressivePassStats) status(encoded uint64) string {
	return fmt.Sprintf("copy_reference_misses=%d trusted_copy_tiles=%d comparison_total_tiles=%d comparison_candidate_tiles=%d comparison_actual_tiles=%d first_non_solid=%d first_success=%d first_success_ratio=%s second_non_solid=%d second_success=%d second_success_ratio=%s remaining_first=%d gray_first=%d gray_encoded=%d first_success_per_encode=%s second_success_per_encode=%s unequal_rect_post_attempts=%d unequal_rect_post_success=%d unequal_rect_post_success_ratio=%s unequal_rect_pre_attempts=%d unequal_rect_pre_success=%d unequal_rect_pre_success_ratio=%s",
		s.copyReferenceMisses, s.trustedCopies, s.comparisonTotal, s.comparisonCandidates, s.comparisonActual,
		s.attempted[0], s.success[0], progressiveRatio(s.success[0], s.attempted[0]), s.attempted[1], s.success[1], progressiveRatio(s.success[1], s.attempted[1]), encoded, s.grayFirst, s.grayEncoded, progressiveRatio(s.success[0], encoded), progressiveRatio(s.success[1], encoded),
		s.dualAttempted[0], s.dualSuccess[0], progressiveRatio(s.dualSuccess[0], s.dualAttempted[0]),
		s.dualAttempted[1], s.dualSuccess[1], progressiveRatio(s.dualSuccess[1], s.dualAttempted[1]))
}
