// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
)

var _ = Describe("CheckFolder", func() {
	const (
		rig   = "projects/rig"
		stand = "projects/stand"
		hash  = "1111111111111111111111111111111111111111"
	)
	var (
		e           *env
		svc         *unit.Service
		hidden, own *project.Key
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		svc = e.open()
		hidden, own = e.project(ctx), e.project(ctx)
		e.apply(ctx, nil, hash, "")
	})
	// applied stores the folders that the two projects last applied from, or "" for a
	// project that applied nothing.
	applied := func(ctx SpecContext, hiddenAt, ownAt string) {
		GinkgoHelper()
		if hiddenAt != "" {
			e.apply(ctx, hidden, hash, hiddenAt)
		}
		if ownAt != "" {
			e.apply(ctx, own, hash, ownAt)
		}
	}
	readable := func(k project.Key) bool { return k == *own }

	DescribeTable("Should deny the folder of a project that the caller cannot retrieve",
		func(ctx SpecContext, ownAt string) {
			applied(ctx, rig, ownAt)
			Expect(svc.CheckFolder(ctx, e.db, rig, readable)).To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(rig)),
				Not(MatchError(ContainSubstring(hidden.String()))),
			))
		},
		Entry("when theirs applied nothing", ""),
		Entry("when theirs applied from another", stand),
	)

	DescribeTable("Should allow a folder",
		func(ctx SpecContext, folder, hiddenAt, ownAt string) {
			applied(ctx, hiddenAt, ownAt)
			Expect(svc.CheckFolder(ctx, e.db, folder, readable)).To(Succeed())
		},
		Entry("that their project applied from", rig, "", rig),
		Entry("that their project applied from, as a hidden one did", rig, rig, rig),
		Entry("that no project applied from", rig, stand, ""),
		Entry("of the Global tier", "", rig, ""),
	)
})
