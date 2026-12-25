// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui

// Track describes one fractional layout segment. Min and Max are terminal-cell
// bounds; Max <= 0 means unbounded.
type Track struct {
	Frac float64
	Min  int
	Max  int
}

func SplitColumns(width int, tracks ...Track) []int {
	return SplitTracks(width, 1, tracks...)
}

func SplitRows(height int, tracks ...Track) []int {
	return SplitTracks(height, 1, tracks...)
}

func SplitTracks(total, gap int, tracks ...Track) []int {
	if len(tracks) == 0 {
		return nil
	}
	gap = maxInt(0, gap)
	budget := total - gap*(len(tracks)-1)
	if budget < 1 {
		budget = 1
	}

	widths := make([]int, len(tracks))
	totalFrac := trackFracTotal(tracks)
	for i, track := range tracks {
		frac := track.Frac
		if frac <= 0 {
			frac = 1
		}
		width := int(float64(budget) * frac / totalFrac)
		if width < 1 {
			width = 1
		}
		if track.Min > 0 && width < track.Min {
			width = track.Min
		}
		if track.Max > 0 && width > track.Max {
			width = track.Max
		}
		widths[i] = width
	}

	shrinkTracks(widths, tracks, budget)
	growTracks(widths, tracks, budget)
	return widths
}

func TracksFit(total, gap int, tracks ...Track) bool {
	if len(tracks) == 0 {
		return true
	}
	minTotal := maxInt(0, gap) * (len(tracks) - 1)
	for _, track := range tracks {
		minTotal += maxInt(1, track.Min)
	}
	return minTotal <= total
}

func PanelInnerWidth(width int) int {
	return maxInt(1, width-4)
}

func TableColumnWidths(panelWidth int, cursor bool, tracks ...Track) []int {
	budget := PanelInnerWidth(panelWidth) - maxInt(0, len(tracks)-1)
	if cursor {
		budget -= 2
	}
	return SplitTracks(maxInt(1, budget), 0, tracks...)
}

func trackFracTotal(tracks []Track) float64 {
	total := 0.0
	for _, track := range tracks {
		if track.Frac > 0 {
			total += track.Frac
		} else {
			total++
		}
	}
	if total <= 0 {
		return float64(len(tracks))
	}
	return total
}

func shrinkTracks(widths []int, tracks []Track, budget int) {
	for sumInts(widths) > budget {
		idx := widestShrinkableTrack(widths, tracks, true)
		if idx < 0 {
			idx = widestShrinkableTrack(widths, tracks, false)
		}
		if idx < 0 {
			return
		}
		widths[idx]--
	}
}

func growTracks(widths []int, tracks []Track, budget int) {
	for sumInts(widths) < budget {
		idx := mostUnderfilledTrack(widths, tracks, budget)
		if idx < 0 {
			return
		}
		widths[idx]++
	}
}

func widestShrinkableTrack(widths []int, tracks []Track, respectMin bool) int {
	idx := -1
	for i, width := range widths {
		floor := 1
		if respectMin && tracks[i].Min > floor {
			floor = tracks[i].Min
		}
		if width <= floor {
			continue
		}
		if idx < 0 || width > widths[idx] {
			idx = i
		}
	}
	return idx
}

func mostUnderfilledTrack(widths []int, tracks []Track, budget int) int {
	totalFrac := trackFracTotal(tracks)
	idx := -1
	bestScore := -1.0
	for i, track := range tracks {
		if track.Max > 0 && widths[i] >= track.Max {
			continue
		}
		frac := track.Frac
		if frac <= 0 {
			frac = 1
		}
		score := float64(budget)*frac/totalFrac - float64(widths[i])
		if idx < 0 || score > bestScore {
			idx = i
			bestScore = score
		}
	}
	return idx
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}
