// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package logtext returns the log of a Core as text for a person.
package logtext

import (
	"strings"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

// Read returns the last 10 MB of the log file at path as text, one entry in each line,
// oldest first. It returns an error when path is empty, because the Core then writes no
// log file, and when the log holds no entry.
func Read(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("the config file of the Core names no log file")
	}
	log, err := installation.ReadLog(path, installation.MaxLogCopy)
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, entry := range installation.ParseLog(log) {
		text.WriteString(format(entry))
	}
	if text.Len() == 0 {
		return nil, errors.New("the log of the Core is empty")
	}
	return []byte(text.String()), nil
}

// format returns e as one line with the local time, and its distance from UTC.
func format(e installation.LogEntry) string {
	words := []string{
		e.Time.Time().Local().Format("2006-01-02T15:04:05.000Z07:00"),
		strings.ToUpper(string(e.Level)),
	}
	if e.Logger != "" {
		words = append(words, e.Logger)
	}
	words = append(words, e.Message)
	if e.Error != nil {
		words = append(words, "error="+*e.Error)
	}
	if e.Fields != nil {
		words = append(words, *e.Fields)
	}
	return strings.Join(words, " ") + "\n"
}
