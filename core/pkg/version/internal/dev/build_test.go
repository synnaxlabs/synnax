// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package dev_test

import (
	"runtime/debug"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/synnax/pkg/version/internal/dev"
)

const commit = "b0fd339bfa11c3205296b9d447ed6904ea309469"

var _ = Describe("Build", func() {
	DescribeTable("ParseBuild",
		func(injected string, expected dev.Build, settings ...debug.BuildSetting) {
			info := &debug.BuildInfo{Settings: settings}
			Expect(dev.ParseBuild(injected, info)).To(Equal(expected))
		},
		Entry("Should be empty when no commit was recorded", "",
			dev.Build{},
			debug.BuildSetting{Key: "GOOS", Value: "linux"},
		),
		Entry("Should read the commit of a clean checkout", "",
			dev.Build{Commit: commit},
			debug.BuildSetting{Key: "vcs", Value: "git"},
			debug.BuildSetting{Key: "vcs.revision", Value: commit},
			debug.BuildSetting{Key: "vcs.modified", Value: "false"},
		),
		Entry("Should read that the checkout was modified", "",
			dev.Build{Commit: commit, Modified: true},
			debug.BuildSetting{Key: "vcs.revision", Value: commit},
			debug.BuildSetting{Key: "vcs.modified", Value: "true"},
		),
		Entry("Should prefer the injected commit", commit,
			dev.Build{Commit: commit},
			debug.BuildSetting{Key: "vcs.revision", Value: "a1b2c3d4e5f6"},
			debug.BuildSetting{Key: "vcs.modified", Value: "true"},
		),
		Entry("Should skip an injected commit that is unknown", dev.Unknown,
			dev.Build{Commit: commit},
			debug.BuildSetting{Key: "vcs.revision", Value: commit},
		),
	)

	It("Should be empty when the binary holds no build information", func() {
		Expect(dev.ParseBuild("", nil)).To(BeZero())
	})

	DescribeTable("Version",
		func(b dev.Build, expected string) {
			Expect(b.Version()).To(Equal(expected))
			Expect(version.IsDev(expected)).To(BeTrue())
		},
		Entry("Should be 0.0.0 with no commit", dev.Build{}, "0.0.0"),
		Entry("Should name the commit",
			dev.Build{Commit: commit}, "0.0.0-dev.b0fd339"),
		Entry("Should keep a commit that is already short",
			dev.Build{Commit: "b0fd3"}, "0.0.0-dev.b0fd3"),
		Entry("Should say that the checkout was modified",
			dev.Build{Commit: commit, Modified: true}, "0.0.0-dev.b0fd339-modified"),
	)
})
