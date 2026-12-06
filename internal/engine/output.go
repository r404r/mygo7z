package engine

import (
	"bytes"
	"strconv"
	"strings"
)

const (
	consoleLimit = 64 << 10
	listingLimit = 16 << 20
)

type limitedOutput struct {
	data      bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	remain := b.limit - b.data.Len()
	if len(p) > remain {
		b.truncated = true
	}
	b.data.Write(p[:min(remain, len(p))])
	return len(p), nil
}

func (b *limitedOutput) text() string {
	data := b.data.Bytes()
	if b.truncated {
		// Do not expose a partial line that might contain a fragment of a
		// password. A complete line can be redacted as a unit.
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	return string(data)
}

type diagnosticOutput struct {
	output         limitedOutput
	line           []byte
	overflow       bool
	pendingCR      bool
	reportProgress ProgressUpdateFunc
	currentFile    func(string) string
}

func (d *diagnosticOutput) Write(p []byte) (int, error) {
	for _, b := range p {
		if d.pendingCR {
			d.pendingCR = false
			if b != '\n' {
				d.progressFrame()
			}
		}
		switch b {
		case '\r':
			d.pendingCR = true
		case '\b':
			d.progressFrame()
		case '\n':
			d.diagnosticLine(true)
		default:
			if len(d.line) < consoleLimit {
				d.line = append(d.line, b)
			} else {
				d.overflow = true
			}
		}
	}
	return len(p), nil
}

func (d *diagnosticOutput) flush() {
	if d.pendingCR {
		d.progressFrame()
	}
	if len(d.line) != 0 {
		d.diagnosticLine(false)
	}
}

func (d *diagnosticOutput) progressFrame() {
	if d.reportProgress != nil && len(d.line) != 0 {
		text := strings.TrimLeft(string(d.line), " \t")
		number, tail, ok := strings.Cut(text, "%")
		if ok && len(number) >= 1 && len(number) <= 3 && strings.Trim(number, "0123456789") == "" {
			percent, _ := strconv.Atoi(number)
			if percent <= 100 {
				update := ProgressUpdate{Percent: percent}
				if !d.overflow && d.currentFile != nil {
					update.CurrentFile = d.currentFile(tail)
				}
				d.reportProgress(update)
			}
		}
	}
	d.line = d.line[:0]
	d.overflow = false
}

func (d *diagnosticOutput) diagnosticLine(newline bool) {
	if d.overflow {
		d.output.truncated = true
	}
	if !d.output.truncated {
		d.output.Write(d.line)
		if newline {
			d.output.Write([]byte{'\n'})
		}
	}
	d.line = d.line[:0]
	d.overflow = false
}
