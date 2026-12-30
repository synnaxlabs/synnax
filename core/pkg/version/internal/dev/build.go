// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package dev names the version of a Core that was built with no release version.
package dev

import "runtime/debug"

// Unknown is what a build injects for a fact about itself that it does not know.
const Unknown = "unknown"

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

// ParseBuild returns the state of the checkout that a binary was built from. The Docker
// build injects its commit and turns off the record of the go command, so an injected
// commit comes first. Without one, the state is what the go command recorded in info,
// which is nothing for a test or a plain go run. info can be nil.
func ParseBuild(injected string, info *debug.BuildInfo) Build {
	if injected != "" && injected != Unknown {
		return Build{Commit: injected}
	}
	var b Build
	if info == nil {
		return b
	}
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
	v := unknownVersion + "-dev." + b.Commit[:min(shortHash, len(b.Commit))]
	if b.Modified {
		v += "-modified"
	}
	return v
}
