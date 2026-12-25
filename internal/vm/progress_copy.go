// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"fmt"
	"io"
)

const progressReportEveryBytes = 5 * 1024 * 1024

func copyWithProgress(dst io.Writer, src io.Reader, total int64, label string, progress func(string)) (int64, error) {
	if progress == nil {
		return io.Copy(dst, src)
	}
	copier := progressCopier{dst: dst, total: total, label: label, progress: progress, nextReport: progressReportEveryBytes}
	return copier.copy(src)
}

type progressCopier struct {
	dst        io.Writer
	total      int64
	label      string
	progress   func(string)
	written    int64
	nextReport int64
}

func (c *progressCopier) copy(src io.Reader) (int64, error) {
	buf := make([]byte, 32*1024)
	for {
		nr, readErr := src.Read(buf)
		if nr > 0 {
			if err := c.copyChunk(buf[:nr]); err != nil {
				return c.written, err
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return c.written, readErr
			}
			break
		}
	}
	c.report()
	return c.written, nil
}

func (c *progressCopier) copyChunk(data []byte) error {
	written, err := writeProgressChunk(c.dst, data)
	c.written += int64(written)
	if c.written >= c.nextReport {
		c.report()
		c.nextReport = nextProgressReport(c.written, c.nextReport)
	}
	if err != nil {
		return err
	}
	if written != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

func (c *progressCopier) report() {
	c.progress(formatByteProgress(c.label, c.written, c.total))
}

func writeProgressChunk(dst io.Writer, data []byte) (int, error) {
	written, err := dst.Write(data)
	if written >= 0 && written <= len(data) {
		return written, err
	}
	if err == nil {
		err = errInvalidWrite
	}
	return 0, err
}

func nextProgressReport(written, nextReport int64) int64 {
	for written >= nextReport {
		nextReport += progressReportEveryBytes
	}
	return nextReport
}

var errInvalidWrite = fmt.Errorf("invalid write result")

func formatByteProgress(label string, current, total int64) string {
	if total > 0 {
		percent := float64(current) * 100 / float64(total)
		return fmt.Sprintf("%s: %s / %s (%.0f%%)", label, formatBytes(current), formatBytes(total), percent)
	}
	return fmt.Sprintf("%s: %s", label, formatBytes(current))
}

func formatBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div := int64(unit)
	exp := 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(value)/float64(div), "KMGTPE"[exp])
}
