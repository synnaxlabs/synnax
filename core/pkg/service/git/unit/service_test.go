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
	"context"

	"github.com/go-git/go-git/v5/plumbing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type files = map[string]string

func unitOf(p *project.Key, v unit.StateVariant) unit.Unit {
	return unit.Unit{Project: p, State: unit.State{Variant: v}}
}

var _ = Describe("Service", func() {
	const (
		stand = "projects/bf_03"
		a     = stand + "/a.json"
	)
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	DescribeTable("Should refuse a configuration with no",
		func(drop func(*unit.ServiceConfig), field string) {
			cfg := e.config()
			drop(&cfg)
			Expect(unit.OpenService(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field+": must be non-nil")),
			))
		},
		Entry("database", func(c *unit.ServiceConfig) { c.DB = nil }, "db"),
		Entry("repository", func(c *unit.ServiceConfig) { c.Git = nil }, "git"),
		Entry("remote", func(c *unit.ServiceConfig) { c.Remote = nil }, "remote"),
		Entry("commits", func(c *unit.ServiceConfig) { c.Commit = nil }, "commit"),
		Entry("projects", func(c *unit.ServiceConfig) { c.Project = nil }, "project"),
		Entry("users", func(c *unit.ServiceConfig) { c.User = nil }, "user"),
	)

	Describe("Retrieve", func() {
		It("Should return each unit that has applied a commit", func(ctx SpecContext) {
			e.follow(ctx, "")
			current, behind, missing, off := e.project(ctx), e.project(ctx),
				e.project(ctx), e.project(ctx)
			// A project that never applied a commit is no unit.
			e.project(ctx)
			first := e.push(ctx, "main", "", files{
				"channels/a.json":       "1",
				"projects/bf_03/a.json": "1",
				"projects/bf_04/a.json": "1",
				"projects/bf_05/a.json": "1",
			})
			second := e.push(ctx, "main", first, files{
				"channels/a.json":       "1",
				"projects/bf_03/a.json": "1",
				"projects/bf_04/a.json": "2",
			})
			e.push(ctx, "main", second, files{
				"channels/a.json":       "1",
				"projects/bf_03/a.json": "1",
				"projects/bf_04/a.json": "3",
			})
			e.apply(ctx, nil, first, "")
			e.apply(ctx, current, first, "projects/bf_03")
			e.apply(ctx, behind, first, "projects/bf_04")
			e.apply(ctx, missing, first, "projects/bf_05")
			e.apply(
				ctx, off, "2175161a62710248f09740f07840553b47c89acf", "projects/bf_06",
			)
			Expect(e.run().Retrieve(ctx)).To(ConsistOf(
				unitOf(nil, unit.CurrentState{}),
				unitOf(current, unit.CurrentState{}),
				unitOf(behind, unit.BehindState{Commits: 2}),
				unitOf(missing, unit.MissingState{}),
				unitOf(off, unit.OffBranchState{}),
			))
		})

		It("Should read the folder of the remote", func(ctx SpecContext) {
			e.follow(ctx, "synnax/config")
			p := e.project(ctx)
			first := e.push(ctx, "main", "", files{
				"README.md":                "1",
				"synnax/config/" + a:       "1",
				"synnax/config/users.json": "1",
			})
			e.push(ctx, "main", first, files{
				"README.md":                "2",
				"synnax/config/" + a:       "2",
				"synnax/config/users.json": "1",
			})
			e.apply(ctx, nil, first, "")
			e.apply(ctx, p, first, stand)
			Expect(e.run().Retrieve(ctx)).To(ConsistOf(
				unitOf(nil, unit.CurrentState{}),
				unitOf(p, unit.BehindState{Commits: 1}),
			))
		})

		It("Should count only the files that an apply reads", func(ctx SpecContext) {
			e.follow(ctx, "")
			p := e.project(ctx)
			at := func(text, record string) files {
				return files{
					".github/workflows/ci.yaml": text,
					".gitignore":                text,
					"README.md":                 text,
					stand + "/README.md":        text,
					"synnax.json":               record,
					a:                           record,
				}
			}
			first := e.push(ctx, "main", "", at("1", "1"))
			e.apply(ctx, nil, first, "")
			e.apply(ctx, p, first, stand)
			second := e.push(ctx, "main", first, at("2", "1"))
			Expect(e.run().Retrieve(ctx)).To(ConsistOf(
				unitOf(nil, unit.CurrentState{}),
				unitOf(p, unit.CurrentState{}),
			))
			e.push(ctx, "main", second, at("2", "2"))
			Expect(e.run().Retrieve(ctx)).To(ConsistOf(
				unitOf(nil, unit.BehindState{Commits: 1}),
				unitOf(p, unit.BehindState{Commits: 1}),
			))
		})

		It("Should return none when the Core follows no branch", func(
			ctx SpecContext,
		) {
			head := e.push(ctx, "main", "", files{a: "1"})
			e.apply(ctx, e.project(ctx), head, stand)
			Expect(e.run().Retrieve(ctx)).To(BeEmpty())
		})

		It("Should return none before the first fetch", func(ctx SpecContext) {
			e.follow(ctx, "")
			e.apply(
				ctx,
				e.project(ctx),
				"2175161a62710248f09740f07840553b47c89acf",
				stand,
			)
			Expect(e.run().Retrieve(ctx)).To(BeEmpty())
		})

		It("Should give a list that the caller can change", func(ctx SpecContext) {
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", files{a: "1"})
			p := e.project(ctx)
			e.apply(ctx, p, head, stand)
			svc := e.run()
			MustSucceed(svc.Retrieve(ctx))[0] = unit.Unit{}
			Expect(svc.Retrieve(ctx)).To(Equal([]unit.Unit{
				unitOf(p, unit.CurrentState{}),
			}))
		})

		It("Should wait for the first compare", func(ctx SpecContext) {
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", files{a: "1"})
			p := e.project(ctx)
			e.apply(ctx, p, head, stand)
			svc := e.open()
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(svc.Retrieve(ended)).Error().To(MatchError(context.Canceled))
			StartRun(svc.Run)
			Expect(svc.Retrieve(ctx)).To(Equal([]unit.Unit{
				unitOf(p, unit.CurrentState{}),
			}))
		})
	})

	Describe("Run", func() {
		var (
			r     remote.Remote
			p     *project.Key
			first string
			svc   *unit.Service
			// changes receives each notification.
			changes chan string
		)
		expectUnits := func(ctx context.Context, units ...unit.Unit) {
			GinkgoHelper()
			Eventually(changes).Should(Receive(Equal("units")))
			Expect(svc.Retrieve(ctx)).To(ConsistOf(units))
		}
		BeforeEach(func(ctx SpecContext) {
			r = e.follow(ctx, "")
			p = e.project(ctx)
			first = e.push(ctx, "main", "", files{a: "1"})
			e.apply(ctx, p, first, stand)
			svc = e.open()
			changes = make(chan string, 10)
			DeferCleanup(svc.Observe().OnChange(func(_ context.Context, s string) {
				changes <- s
			}))
			StartRun(svc.Run)
			expectUnits(ctx, unitOf(p, unit.CurrentState{}))
		})
		It("Should follow a fetch, and then an apply", func(ctx SpecContext) {
			second := e.push(ctx, "main", first, files{a: "2"})
			expectUnits(ctx, unitOf(p, unit.BehindState{Commits: 1}))
			e.apply(ctx, p, second, stand)
			expectUnits(ctx, unitOf(p, unit.CurrentState{}))
		})

		It("Should follow the first apply of a unit", func(ctx SpecContext) {
			e.apply(ctx, nil, first, "")
			expectUnits(
				ctx,
				unitOf(nil, unit.CurrentState{}),
				unitOf(p, unit.CurrentState{}),
			)
		})

		It("Should follow a new branch of the remote", func(ctx SpecContext) {
			e.push(ctx, "stands/bf_03", "", files{"README.md": "1"})
			e.write(ctx, func(tx gorp.Tx) error {
				return e.GitRemote.NewWriter(tx).Apply(ctx, r.Key, remote.NewSetAction(
					remote.SetPayload{Path: []string{"branch"}, Value: "stands/bf_03"},
				))
			})
			expectUnits(ctx, unitOf(p, unit.OffBranchState{}))
		})

		It("Should lose the units of a tree that moved until the next apply", func(
			ctx SpecContext,
		) {
			moved := e.push(ctx, "main", first, files{"synnax/" + a: "1"})
			expectUnits(ctx, unitOf(p, unit.MissingState{}))
			e.write(ctx, func(tx gorp.Tx) error {
				return e.GitRemote.NewWriter(tx).Apply(ctx, r.Key, remote.NewSetAction(
					remote.SetPayload{Path: []string{"folder"}, Value: "synnax"},
				))
			})
			expectUnits(ctx, unitOf(p, unit.OffBranchState{}))
			e.apply(ctx, p, moved, stand)
			expectUnits(ctx, unitOf(p, unit.CurrentState{}))
		})

		It("Should drop a project that is deleted", func(ctx SpecContext) {
			e.write(ctx, func(tx gorp.Tx) error {
				return e.Project.NewWriter(tx).Delete(ctx, *p)
			})
			expectUnits(ctx)
		})

		It("Should drop every unit when the remote is deleted", func(
			ctx SpecContext,
		) {
			e.write(ctx, func(tx gorp.Tx) error {
				return e.GitRemote.NewWriter(tx).Delete(ctx, r.Key)
			})
			expectUnits(ctx)
		})

		It("Should drop every unit until it can read the branch again", func(
			ctx SpecContext,
		) {
			broken := e.pushTree(ctx, "main", first, plumbing.NewHash(
				"2175161a62710248f09740f07840553b47c89acf",
			))
			expectUnits(ctx)
			e.push(ctx, "main", broken, files{a: "1"})
			expectUnits(ctx, unitOf(p, unit.CurrentState{}))
		})

		It("Should stay silent when no unit changed", func(ctx SpecContext) {
			other := e.push(
				ctx,
				"main",
				first,
				files{a: "1", "projects/bf_04/a.json": "1"},
			)
			e.push(ctx, "main", other, files{a: "2", "projects/bf_04/a.json": "1"})
			expectUnits(ctx, unitOf(p, unit.BehindState{Commits: 1}))
			Expect(changes).ToNot(Receive())
		})
	})
})
