// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"bytes"
	"compress/gzip"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// ReadLog returns the end of the log of the Core: whole lines in order of time, up to
// limit bytes. The log is the file at path and the older files that the Core moved
// aside, which stand beside it. ReadLog returns no bytes when there is no log.
func ReadLog(path string, limit int) (_ []byte, err error) {
	// Windows lets the Core move a log aside while this root has it open.
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, errors.Skip(err, os.ErrNotExist)
	}
	defer func() { err = errors.Combine(err, dir.Close()) }()
	name := filepath.Base(path)
	data, cut, err := readEnd(dir, name, limit)
	if errors.Skip(err, os.ErrNotExist) != nil {
		return nil, err
	}
	older, err := olderLogs(dir, name)
	if err != nil {
		return nil, err
	}
	parts := [][]byte{data}
	for _, name = range older {
		limit -= len(data)
		if cut || limit <= 0 {
			break
		}
		// The Core removes old files while it runs, and a loss of power can damage one.
		// The newer lines matter more.
		if data, cut, err = readEnd(dir, name, limit); err != nil {
			break
		}
		parts = append(parts, data)
	}
	slices.Reverse(parts)
	return bytes.Join(parts, nil), nil
}

const (
	compressedLog = ".gz"
	// olderLogTime is the format of the time in the name of an older log file.
	olderLogTime = "2006-01-02T15-04-05.000"
)

// olderLogs returns the names of the files that the Core moved aside when the log name
// was full, newest first.
func olderLogs(dir *os.Root, name string) ([]string, error) {
	entries, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	ext := filepath.Ext(name)
	prefix := strings.TrimSuffix(name, ext) + "-"
	times := make(map[string]string)
	for _, entry := range entries {
		file := entry.Name()
		stamp, isLog := strings.CutPrefix(
			strings.TrimSuffix(file, compressedLog),
			prefix,
		)
		if !isLog || !strings.HasSuffix(stamp, ext) {
			continue
		}
		stamp = strings.TrimSuffix(stamp, ext)
		if _, err = time.Parse(olderLogTime, stamp); err != nil {
			continue
		}
		// While the Core compresses a file, both are there, and only the first is
		// whole.
		if _, seen := times[stamp]; !seen || !strings.HasSuffix(file, compressedLog) {
			times[stamp] = file
		}
	}
	stamps := make([]string, 0, len(times))
	for stamp := range times {
		stamps = append(stamps, stamp)
	}
	slices.Sort(stamps)
	slices.Reverse(stamps)
	names := make([]string, len(stamps))
	for i, stamp := range stamps {
		names[i] = times[stamp]
	}
	return names, nil
}

// readDir returns what dir holds.
func readDir(dir *os.Root) (_ []os.DirEntry, err error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	return f.ReadDir(-1)
}

// readEnd returns the last whole lines of the log file name in dir, up to limit bytes,
// and whether it left out a line. It decompresses a compressed file.
func readEnd(dir *os.Root, name string, limit int) (_ []byte, cut bool, err error) {
	f, err := dir.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if strings.HasSuffix(name, compressedLog) {
		r, err := gzip.NewReader(f)
		if err != nil {
			return nil, false, err
		}
		return lastLines(r, limit)
	}
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	// One more byte shows whether the first line is whole.
	if start := info.Size() - int64(limit) - 1; start > 0 {
		if _, err = f.Seek(start, io.SeekStart); err != nil {
			return nil, false, err
		}
	}
	return lastLines(f, limit)
}

// lastLines returns the last whole lines of r, up to limit bytes, and whether it left
// out a line. It keeps no more than twice limit in memory.
func lastLines(r io.Reader, limit int) ([]byte, bool, error) {
	var data []byte
	for {
		next, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
		if err != nil {
			return nil, false, err
		}
		data = append(data, next...)
		if len(data) > limit+1 {
			data = data[len(data)-limit-1:]
		}
		if len(next) <= limit {
			lines, cut := wholeLines(data, limit)
			return lines, cut, nil
		}
	}
}

// LastLines returns the last whole lines of log, up to limit bytes.
func LastLines(log []byte, limit int) []byte {
	lines, _ := wholeLines(log, limit)
	return lines
}

// wholeLines returns the last whole lines of data, up to limit bytes, and whether it
// left out a line.
func wholeLines(data []byte, limit int) ([]byte, bool) {
	start := len(data) - limit
	if start <= 0 {
		return data, false
	}
	// A line starts after the end of another.
	i := bytes.IndexByte(data[start-1:], '\n')
	if i < 0 {
		return nil, true
	}
	return data[start+i:], true
}

// logBufferSize is the most that read returns.
const logBufferSize = 1 << 20

// LogBuffer keeps the end of the log of a Core that writes no log file. Each write is
// one line. The zero value is ready to use. LogBuffer is safe for concurrent use.
type LogBuffer struct {
	mu struct {
		sync.Mutex
		data []byte
	}
}

var _ io.Writer = (*LogBuffer)(nil)

// Write implements io.Writer. It never fails.
func (b *LogBuffer) Write(line []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mu.data = append(b.mu.data, line...)
	if len(b.mu.data) > 2*logBufferSize {
		end, _ := wholeLines(b.mu.data, logBufferSize)
		b.mu.data = append(b.mu.data[:0], end...)
	}
	return len(line), nil
}

// read returns the last whole lines, up to limit bytes and at most 1 MB.
func (b *LogBuffer) read(limit int) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	end, _ := wholeLines(b.mu.data, min(limit, logBufferSize))
	return bytes.Clone(end)
}

// ParseLog returns the entries of log, which holds one JSON object in each line. It
// leaves out each line that the Core did not write.
func ParseLog(log []byte) []LogEntry {
	var entries []LogEntry
	for line := range bytes.Lines(log) {
		if entry, ok := parseLogEntry(line); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

func parseLogEntry(line []byte) (LogEntry, bool) {
	// A line of the Driver that names no place in its code has two callers.
	dec := jsontext.NewDecoder(
		bytes.NewReader(line),
		jsontext.AllowDuplicateNames(true),
	)
	if start, err := dec.ReadToken(); err != nil || start.Kind() != '{' {
		return LogEntry{}, false
	}
	var (
		entry  LogEntry
		fields []string
	)
	for dec.PeekKind() == '"' {
		name, err := dec.ReadToken()
		if err != nil {
			return LogEntry{}, false
		}
		// The next read changes the token.
		key := name.String()
		value, err := dec.ReadValue()
		if err != nil {
			return LogEntry{}, false
		}
		text := Printable(fieldText(value))
		switch key {
		case "level":
			entry.Level = logLevel(text)
		case "ts":
			var seconds float64
			if err = json.Unmarshal(value, &seconds); err != nil {
				return LogEntry{}, false
			}
			entry.Time = telem.TimeStamp(seconds * float64(telem.Second))
		case "logger":
			entry.Logger = text
		case "msg":
			entry.Message = text
		case "error":
			entry.Error = &text
		case "caller", "stacktrace", "errorVerbose":
			// These help only a person who reads the code, who has the whole log.
		default:
			fields = append(fields, key+"="+text)
		}
	}
	if end, err := dec.ReadToken(); err != nil || end.Kind() != '}' {
		return LogEntry{}, false
	}
	if len(fields) > 0 {
		entry.Fields = new(strings.Join(fields, " "))
	}
	return entry, entry.Time != 0 && entry.Level.IsValid()
}

// fieldText returns the text of the JSON value v: a string without its quotes, and each
// other value as JSON.
func fieldText(v jsontext.Value) string {
	var s string
	if v.Kind() == '"' && json.Unmarshal(v, &s) == nil {
		return s
	}
	return v.String()
}

// color matches the codes that color a text in a terminal.
var color = regexp.MustCompile("\x1b\\[[0-9;]*m")

// PlainText returns text without the codes that color it in a terminal.
func PlainText(text string) string { return color.ReplaceAllString(text, "") }

// Printable returns text as one line that cannot control a terminal: without the codes
// that color it, and with a space in place of each control character. A client or
// another program can choose a part of what the Core logs and reports.
func Printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, PlainText(text))
}

// logLevel returns the level that the Core writes as name.
func logLevel(name string) LogLevel {
	switch name {
	case "dpanic", "panic":
		return LogLevelFatal
	default:
		return LogLevel(name)
	}
}
