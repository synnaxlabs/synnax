// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

const (
	// maxLogSize is the most text, in bytes, that the log of one rack holds. That is
	// about 1000 entries, as many as the Console shows of the log of a Core.
	maxLogSize = 256 << 10
	// maxLogTextSize is the most bytes that one text of an entry holds.
	maxLogTextSize = 8 << 10
	// logEntryOverhead is what an entry counts for beside its texts.
	logEntryOverhead = 64
)

// logs holds the newest log entries of each rack, in memory only. It is safe for
// concurrent use.
type logs struct {
	mu struct {
		sync.Mutex
		racks map[Key]*rackLog
	}
}

// rackLog is the log of one rack, oldest entry first.
type rackLog struct {
	entries []installation.LogEntry
	size    int
}

func newLogs() *logs {
	l := &logs{}
	l.mu.racks = make(map[Key]*rackLog)
	return l
}

func (l *logs) append(key Key, entries []installation.LogEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	log, ok := l.mu.racks[key]
	if !ok {
		log = &rackLog{}
		l.mu.racks[key] = log
	}
	for _, entry := range entries {
		entry = cleanLogEntry(entry)
		log.entries = append(log.entries, entry)
		log.size += logEntrySize(entry)
	}
	drop := 0
	for log.size > maxLogSize {
		log.size -= logEntrySize(log.entries[drop])
		drop++
	}
	log.entries = slices.Delete(log.entries, 0, drop)
}

func (l *logs) read(key Key) []installation.LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	log, ok := l.mu.racks[key]
	if !ok {
		return nil
	}
	return slices.Clone(log.entries)
}

// dropDeleted drops the logs of the racks that a transaction deleted.
func (l *logs) dropDeleted(_ context.Context, changes gorp.TxReader[Key, *Rack]) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for change := range changes {
		if change.Kind == gorp.ChangeDelete {
			delete(l.mu.racks, change.Key)
		}
	}
}

// cleanLogEntry returns entry with texts that are short and cannot control a terminal,
// because a rack can send any text.
func cleanLogEntry(entry installation.LogEntry) installation.LogEntry {
	entry.Logger = cleanLogText(entry.Logger)
	entry.Message = cleanLogMessage(entry.Message)
	if entry.Error != nil {
		entry.Error = new(cleanLogText(*entry.Error))
	}
	if entry.Fields != nil {
		entry.Fields = new(cleanLogText(*entry.Fields))
	}
	return entry
}

func cleanLogText(text string) string {
	return installation.Printable(cutLogText(text))
}

// cleanLogMessage keeps the line breaks of text, as the Driver prints its configuration
// on several lines.
func cleanLogMessage(text string) string {
	lines := strings.Split(cutLogText(text), "\n")
	for i, line := range lines {
		lines[i] = installation.Printable(line)
	}
	return strings.Join(lines, "\n")
}

func cutLogText(text string) string {
	if len(text) <= maxLogTextSize {
		return text
	}
	// The cut can split a character.
	return strings.ToValidUTF8(text[:maxLogTextSize], "") + "..."
}

func logEntrySize(entry installation.LogEntry) int {
	size := logEntryOverhead + len(entry.Logger) + len(entry.Message)
	if entry.Error != nil {
		size += len(*entry.Error)
	}
	if entry.Fields != nil {
		size += len(*entry.Fields)
	}
	return size
}

// AppendLog adds entries, oldest first, to the end of the log of the rack with key. The
// service keeps only the newest 256 KB of the log, in memory, until the rack is deleted
// or the Core stops. Each text holds at most 8 KB, and only a message keeps its line
// breaks.
func (s *Service) AppendLog(key Key, entries ...installation.LogEntry) {
	s.logs.append(key, entries)
}

// Log returns the newest log entries that the rack with key sent, oldest first.
func (s *Service) Log(key Key) []installation.LogEntry { return s.logs.read(key) }
