// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package dev

import "runtime/debug"

const (
	unknownVersion = "0.0.0"
	shortHash      = 7
)

// Build is the state of the Git checkout that a binary was built from.
type Build struct {
	// Commit is the full hash of the commit, or empty when it is not known.
	Commit string
	// Modified is whether the checkout held changes that were not committed.
	Modified bool
}

// ParseBuild returns the state of the checkout that the go command recorded in info. It
// records none for a test or for go run.
func ParseBuild(info *debug.BuildInfo) Build {
	var b Build
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			b.Commit = s.Value
		case "vcs.modified":
			b.Modified = s.Value == "true"
		}
	}
	return b
}

// Version returns the version of the dev build, such as 0.0.0-dev.b0fd339, or
// 0.0.0-dev.b0fd339-modified for a modified checkout. It returns 0.0.0 when the commit
// is not known.
func (b Build) Version() string {
	if b.Commit == "" {
		return unknownVersion
	}
	v := unknownVersion + "-dev." + b.Commit[:shortHash]
	if b.Modified {
		v += "-modified"
	}
	return v
}
