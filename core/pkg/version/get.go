// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package version gives the version, commit, and build time of the Core. It also
// compares semantic versions.
package version

import (
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/pkg/version/internal/dev"
	"go.uber.org/zap"
)

const unknown = "unknown"

var (
	version   string
	gitCommit string
	buildDate string
)

// readBuild prefers the injected commit, since a build outside a Git checkout, such as
// one for a Docker image, records none.
var readBuild = sync.OnceValue(func() dev.Build {
	if gitCommit != "" && gitCommit != unknown {
		return dev.Build{Commit: gitCommit}
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return dev.Build{}
	}
	return dev.ParseBuild(info)
})

// Get returns the version injected at build time. A build without one is a dev build,
// and its version names its commit when that is known, such as 0.0.0-dev.b0fd339.
func Get() string {
	if version != "" {
		return version
	}
	return readBuild().Version()
}

// Commit returns the Git commit of the build, or "unknown".
func Commit() string {
	if commit := readBuild().Commit; commit != "" {
		return commit
	}
	return unknown
}

// Time returns the build date as a time.Time, or the zero time when it was not injected
// or does not parse.
func Time() time.Time {
	if buildDate == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, buildDate)
	if err != nil {
		zap.S().Errorw("failed to parse build date", "error", err, "date", buildDate)
		return time.Time{}
	}
	return t
}

// Full returns the version with the commit and build date when they are known.
func Full() string {
	v := Get()
	commit := Commit()
	d := buildDate
	if d == "" {
		d = unknown
	}
	if commit != unknown && d != unknown {
		return fmt.Sprintf("%s (commit: %s, built: %s)", v, commit[:7], d)
	} else if commit != unknown {
		return fmt.Sprintf("%s (commit: %s)", v, commit[:7])
	}
	return v
}
