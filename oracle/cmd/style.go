// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cmd

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/synnaxlabs/oracle/internal/ansi"
)

var (
	successStyle = ansi.Green.Bold()
	errorStyle   = ansi.Red.Bold()
	infoStyle    = ansi.Cyan
	dimStyle     = ansi.DimGray
	pluginStyle  = ansi.Pink
	fileStyle    = ansi.Orange
	countStyle   = ansi.Purple.Bold()
)

// Symbols for output.
const (
	symbolSuccess = "✓"
	symbolError   = "✗"
	symbolArrow   = "→"
	symbolDot     = "·"
	symbolSpark   = "⚡"
	symbolFile    = "◈"
	symbolCheck   = "◆"
)

// printer writes styled output to out and errors to errOut. It keeps the first write
// error and skips every write after it.
type printer struct {
	out    io.Writer
	errOut io.Writer
	err    error
}

func (p *printer) fprintf(w io.Writer, format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(w, format, args...)
	}
}

func (p *printer) printf(
	format string,
	args ...any,
) {
	p.fprintf(p.out, format, args...)
}

func (p *printer) banner() {
	banner := ansi.Purple.Bold().Render("oracle")
	spark := ansi.Yellow.Render(symbolSpark)
	p.printf("%s %s\n\n", spark, banner)
}

func (p *printer) success(msg string) {
	sym := successStyle.Render(symbolSuccess)
	p.printf("%s %s\n", sym, successStyle.Render(msg))
}

// fail writes msg to errOut, styling only its first line.
func (p *printer) fail(msg string) {
	first, rest, _ := strings.Cut(strings.TrimRight(msg, "\n"), "\n")
	sym := errorStyle.Render(symbolError)
	p.fprintf(p.errOut, "%s %s\n", sym, errorStyle.Render(first))
	if rest != "" {
		p.fprintf(p.errOut, "%s\n", rest)
	}
}

func (p *printer) info(msg string) {
	sym := infoStyle.Render(symbolArrow)
	p.printf("%s %s\n", sym, msg)
}

func (p *printer) dim(msg string) {
	p.printf("%s\n", dimStyle.Render(msg))
}

func (p *printer) pluginDone(plugin string, fileCount int) {
	name := pluginStyle.Render(plugin)
	c := countStyle.Render(strconv.Itoa(fileCount))
	word := "file"
	if fileCount != 1 {
		word = "files"
	}
	p.printf("  %s %s %s %s\n", name, symbolArrow, c, word)
}

func (p *printer) fileWritten(plugin, path string) {
	name := pluginStyle.Render(plugin)
	f := fileStyle.Render(path)
	p.printf(
		"  %s %s %s %s\n",
		dimStyle.Render(symbolFile),
		name,
		dimStyle.Render(symbolArrow),
		f,
	)
}

func (p *printer) schemaCount(count int) {
	c := countStyle.Render(strconv.Itoa(count))
	word := "schema"
	if count != 1 {
		word = "schemas"
	}
	p.printf("%s %s %s found\n", infoStyle.Render(symbolCheck), c, word)
}

func (p *printer) syncedCount(written, unchanged int) {
	if written == 0 {
		p.printf(
			"%s %s\n",
			dimStyle.Render(symbolDot),
			dimStyle.Render("already up to date"),
		)
		return
	}
	w := countStyle.Render(strconv.Itoa(written))
	word := "file"
	if written != 1 {
		word = "files"
	}
	msg := fmt.Sprintf("%s %s synced", w, word)
	if unchanged > 0 {
		msg += dimStyle.Render(fmt.Sprintf(" (%d unchanged)", unchanged))
	}
	p.success(msg)
}

func (p *printer) diagnostics(diagnosticStr string) {
	if diagnosticStr == "" {
		return
	}
	for line := range strings.SplitSeq(diagnosticStr, "\n") {
		if line == "" {
			continue
		}
		p.printf("  %s %s\n", errorStyle.Render(symbolDot), line)
	}
}

func (p *printer) formattingStart(count int) {
	c := countStyle.Render(strconv.Itoa(count))
	word := "schema"
	if count != 1 {
		word = "schemas"
	}
	p.printf("  %s %s %s\n", dimStyle.Render("formatting"), c, word)
}

func (p *printer) formattingDone(formatted int) {
	if formatted == 0 {
		p.printf(
			"    %s %s\n",
			dimStyle.Render(symbolArrow),
			dimStyle.Render("all schemas formatted"),
		)
		return
	}
	c := countStyle.Render(strconv.Itoa(formatted))
	word := "file"
	if formatted != 1 {
		word = "files"
	}
	p.printf(
		"    %s %s %s %s\n",
		infoStyle.Render(symbolArrow),
		dimStyle.Render("formatted"),
		c,
		word,
	)
}

// formatPlan announces the format pass: the generated files to format and the files the
// cache skips.
func (p *printer) formatPlan(toFormat, cached int) {
	p.plan("formatting", toFormat, "file", cached, "cached")
}

// writePlan announces the write pass. A file whose formatted bytes match the file on
// disk counts as unchanged.
func (p *printer) writePlan(toWrite, unchanged int) {
	if toWrite == 0 && unchanged == 0 {
		return
	}
	p.plan("writing", toWrite, "file", unchanged, "unchanged")
}

func (p *printer) bufGenerateStart(changedProtos int) {
	if changedProtos == 0 {
		p.printf("  %s\n", dimStyle.Render("buf generate"))
		return
	}
	p.printf(
		"  %s %s %s\n",
		dimStyle.Render("buf generate"),
		dimStyle.Render("over"),
		countWord(changedProtos, "proto"),
	)
}

// bufGenerateDone reports a cache hit, or else the time buf generate took.
func (p *printer) bufGenerateDone(cached bool, d time.Duration) {
	if cached {
		p.printf(
			"    %s %s\n",
			infoStyle.Render(symbolArrow),
			dimStyle.Render("cached"),
		)
		return
	}
	p.arrowDone(d)
}

// plan writes "<verb> <n> <noun>(s) (<aux> <auxLabel>)". It leaves out the auxiliary
// clause when aux is 0, and writes only that clause when n is 0.
func (p *printer) plan(verb string, n int, noun string, aux int, auxLabel string) {
	if n == 0 {
		p.printf(
			"  %s %s\n",
			dimStyle.Render(verb),
			dimStyle.Render(fmt.Sprintf("%d %s, nothing to do", aux, auxLabel)),
		)
		return
	}
	var suffix string
	if aux > 0 {
		suffix = dimStyle.Render(fmt.Sprintf(" (%d %s)", aux, auxLabel))
	}
	p.printf("  %s %s%s\n", dimStyle.Render(verb), countWord(n, noun), suffix)
}

// arrowDone writes the "→ done in <duration>" line that ends a timed step.
func (p *printer) arrowDone(d time.Duration) {
	p.printf(
		"    %s %s %s\n",
		infoStyle.Render(symbolArrow),
		dimStyle.Render("done in"),
		dimStyle.Render(fmtDuration(d)),
	)
}

// countWord renders "<n> <singular>" or "<n> <singular>s" with n in
// the count style. The singular form is the bare noun ("file",
// "proto", "schema"); the plural is formed by appending "s".
func countWord(n int, singular string) string {
	noun := singular
	if n != 1 {
		noun = singular + "s"
	}
	return countStyle.Render(strconv.Itoa(n)) + " " + noun
}

// fmtDuration renders a duration in a tight, human-friendly form: ms
// under a second, decimal seconds otherwise.
func fmtDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}
