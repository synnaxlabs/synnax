// Copyright 2027 Synnax Labs, Inc.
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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ReadPull", func() {
	const (
		format   = "synnax.json"
		channels = "channels/pumps.json"
		rig      = "projects/rig"
		stand    = "projects/stand"
	)
	var (
		e   *env
		svc *unit.Service
	)
	named := func(name string) string { return `{"name": "` + name + `"}` }
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		svc = e.open()
	})
	create := func(ctx context.Context, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		e.write(ctx, func(tx gorp.Tx) error {
			return e.Project.NewWriter(tx).Create(ctx, &p)
		})
		return &p.Key
	}
	pull := func(ctx context.Context, p unit.Pull) (unit.Pulled, error) {
		return svc.ReadPull(ctx, p, func(project.Key) bool { return true })
	}
	// only allows the projects of keys, as a role with rights on single projects does.
	only := func(keys ...project.Key) func(project.Key) bool {
		return func(k project.Key) bool { return slices.Contains(keys, k) }
	}
	// tree returns files with the file that every tree has.
	tree := func(fs files) files {
		return lo.Assign(fs, files{format: "{}"})
	}

	Describe("The files", func() {
		It("Should fetch the head of the branch", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.Commit(tree(files{rig + "/project.json": named("Rig")}))
			e.connect(ctx, repository, "")
			MustSucceed(pull(ctx, unit.Pull{Project: p}))
			head := repository.Commit(files{rig + "/logs/events.json": "1"})
			Expect(pull(ctx, unit.Pull{Project: p})).To(SatisfyAll(
				HaveField("Commit", head),
				HaveField("Path", rig),
				HaveField("Project", p),
				HaveField("Files", files{
					format:                    "{}",
					rig + "/project.json":     named("Rig"),
					rig + "/logs/events.json": "1",
				}),
			))
		})

		It("Should ask the host nothing for a commit that the Core holds", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			// The host of this remote refuses each connection.
			e.follow(ctx, "")
			on := tree(files{rig + "/project.json": named("Rig")})
			first := e.push(ctx, "main", "", on)
			second := e.push(ctx, "main", first, files{format: "{}"})
			Expect(second).ToNot(Equal(first))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: first})).To(SatisfyAll(
				HaveField("Commit", first), HaveField("Files", on),
			))
			Expect(pull(ctx, unit.Pull{Commit: second})).To(HaveField("Commit", second))
		})

		It(
			"Should read the global records without the projects",
			func(ctx SpecContext) {
				e.follow(ctx, "")
				head := e.push(ctx, "main", "", tree(files{
					channels: "1", rig + "/project.json": named("Rig"),
				}))
				Expect(pull(ctx, unit.Pull{Commit: head})).To(SatisfyAll(
					HaveField("Path", ""),
					HaveField("Project", BeNil()),
					HaveField("Files", tree(files{channels: "1"})),
				))
			},
		)

		It("Should read the tree from the folder of the remote", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "config")
			head := e.push(ctx, "main", "", files{
				"README.md":                        "The stands",
				"config/" + format:                 "{}",
				"config/" + rig + "/project.json":  named("Rig"),
				"other/" + stand + "/project.json": named("Rig"),
			})
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).To(HaveField(
				"Files", tree(files{rig + "/project.json": named("Rig")}),
			))
		})
	})

	Describe("The folder of a project", func() {
		It("Should be the one of its last commit after a rename in Git", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			first := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				rig + "/project.json":   named("Pump rig"),
				stand + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).
				To(HaveField("Path", rig))
		})

		It("Should be the one with its name after a move in Git", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			first := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				stand + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).To(SatisfyAll(
				HaveField("Path", stand),
				HaveField(
					"BaseFiles",
					tree(files{rig + "/project.json": named("Rig")}),
				),
			))
		})

		It("Should be named by the caller when the folder and the name changed", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			first := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				stand + "/project.json": named("Stand"),
			}))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).Error().To(
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring(
						`the branch has no folder of the project "Rig"`,
					)),
				),
			)
			Expect(pull(ctx, unit.Pull{Project: p, Path: stand, Commit: head})).To(
				SatisfyAll(HaveField("Project", p), HaveField("Path", stand)),
			)
		})
	})

	Describe("The project of a folder", func() {
		It("Should be the one with its name", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Path: rig, Commit: head})).
				To(HaveField("Project", p))
		})

		It("Should be none, with the projects that it may be", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			first := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				stand + "/project.json": named("Stand"),
			}))
			Expect(pull(ctx, unit.Pull{Path: stand, Commit: head})).To(SatisfyAll(
				HaveField("Project", BeNil()),
				HaveField("Candidates", []project.Key{*p}),
				HaveField("Base", BeNil()),
			))
		})

		It("Should fail when the caller cannot read the project", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, p, head, rig)
			Expect(svc.ReadPull(
				ctx, unit.Pull{Path: rig, Commit: head}, only(),
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("no project that the caller can retrieve")),
				Not(MatchError(ContainSubstring(p.String()))),
			))
		})

		DescribeTable("Should fail when no project of the caller applied from it",
			func(ctx SpecContext, name string, applied bool, p unit.Pull, picks bool) {
				hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
				e.follow(ctx, "")
				p.Commit = e.push(ctx, "main", "", tree(files{
					rig + "/project.json": named(name),
				}))
				if applied {
					e.apply(ctx, hidden, p.Commit, rig)
				}
				if picks {
					p.Project = own
				}
				Expect(svc.ReadPull(ctx, p, only(*own))).Error().
					To(MatchError(access.ErrDenied))
				Expect(pull(ctx, p)).To(HaveField("Path", rig))
			},
			Entry("but a hidden one did", "Rig", true, unit.Pull{Path: rig}, true),
			Entry("but a hidden one did, and the file has the name of theirs",
				"Stand", true, unit.Pull{Path: rig}, false),
			Entry("and it has the name of a hidden one",
				"Rig", false, unit.Pull{Path: rig}, true),
			Entry("and it has the name of theirs",
				"Stand", false, unit.Pull{Path: rig}, true),
			Entry("and the pull finds it by the name of theirs",
				"Stand", false, unit.Pull{}, true),
			Entry("and it has the name of no project",
				"Pump", false, unit.Pull{Path: rig}, true),
		)

		It("Should fail for the old folder of a hidden project", func(
			ctx SpecContext,
		) {
			hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Pump"),
			}))
			moved := e.push(ctx, "main", old, tree(files{
				"projects/valve/project.json": named("Rig"),
			}))
			e.apply(ctx, hidden, moved, "projects/valve")
			Expect(svc.ReadPull(
				ctx, unit.Pull{Project: own, Path: rig, Commit: old}, only(*own),
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should be the one that also applied from it as a hidden one did", func(
			ctx SpecContext,
		) {
			hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", tree(files{
				rig + "/project.json": named("Rig"),
			}))
			e.apply(ctx, hidden, head, rig)
			e.apply(ctx, own, head, rig)
			Expect(svc.ReadPull(
				ctx, unit.Pull{Path: rig, Commit: head}, only(*own),
			)).To(HaveField("Project", own))
		})

		It("Should refuse a path with no project", func(ctx SpecContext) {
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", tree(files{channels: "1"}))
			Expect(pull(ctx, unit.Pull{Path: rig, Commit: head})).Error().
				To(MatchError(validate.ErrValidation))
		})

		It("Should refuse two folders with one name", func(ctx SpecContext) {
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", tree(files{
				rig + "/project.json":   named("Rig"),
				stand + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Path: rig, Commit: head})).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("The base", func() {
		It("Should be the last commit of the unit", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			on := tree(files{rig + "/project.json": named("Rig"), rig + "/a.json": "1"})
			first := e.push(ctx, "main", "", on)
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				rig + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).To(SatisfyAll(
				HaveField("Base", new(first)), HaveField("BaseFiles", on),
			))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head, NoBase: true})).To(
				SatisfyAll(
					HaveField("Base", BeNil()),
					HaveField("BaseFiles", BeEmpty()),
					HaveField("Last", HaveField("Hash", first)),
				),
			)
		})

		It("Should fetch a commit that the Core lacks", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.GiveAnyCommit()
			head := repository.Commit(tree(files{rig + "/project.json": named("Rig")}))
			lost := repository.CommitLost(files{rig + "/a.json": "1"})
			e.connect(ctx, repository, "")
			e.apply(ctx, p, lost, rig)
			Expect(pull(ctx, unit.Pull{Project: p})).To(SatisfyAll(
				HaveField("Commit", head),
				HaveField("Base", new(lost)),
				HaveField("BaseFiles", HaveKeyWithValue(rig+"/a.json", "1")),
			))
		})

		It("Should fail when the host does not give the commit", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.Commit(tree(files{rig + "/project.json": named("Rig")}))
			lost := repository.CommitLost(files{rig + "/a.json": "1"})
			e.connect(ctx, repository, "")
			e.apply(ctx, p, lost, rig)
			Expect(pull(ctx, unit.Pull{Project: p})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("the Core lacks "+lost)),
				MatchError(ContainSubstring("The host does not give this commit")),
				MatchError(ContainSubstring("pull with no base")),
			))
			Expect(pull(ctx, unit.Pull{Project: p, NoBase: true})).
				To(HaveField("Base", BeNil()))
		})

		It("Should fail when the commit has no folder of the unit", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			first := e.push(ctx, "main", "", tree(files{channels: "1"}))
			e.apply(ctx, p, first, rig)
			head := e.push(ctx, "main", first, tree(files{
				rig + "/project.json": named("Rig"),
			}))
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).Error().To(
				SatisfyAll(
					MatchError(unit.ErrNoFolder),
					MatchError(ContainSubstring("pull with no base")),
				),
			)
		})
	})

	Describe("The branch", func() {
		DescribeTable("Should refuse a commit that it does not hold",
			func(
				ctx SpecContext,
				other func(context.Context, testutil.Repository) git.Hash,
			) {
				repository := testutil.NewRepository()
				repository.Commit(tree(nil))
				e.connect(ctx, repository, "")
				Expect(pull(ctx, unit.Pull{Commit: other(ctx, repository)})).Error().To(
					SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(`is not on the branch "main"`)),
						MatchError(ContainSubstring("commit: ")),
					),
				)
			},
			Entry("in the Core", func(
				ctx context.Context, _ testutil.Repository,
			) git.Hash {
				return e.push(ctx, "stand_3", "", tree(files{channels: "1"}))
			}),
			Entry("on a branch from its head", func(
				_ context.Context, r testutil.Repository,
			) git.Hash {
				other := r.CommitLost(files{channels: "1"})
				r.Git(nil, "branch", "stand_3", other)
				return other
			}),
			Entry("on no branch", func(context.Context, testutil.Repository) git.Hash {
				return "2175161a62710248f09740f07840553b47c89acf"
			}),
		)

		It("Should fetch a commit that came after the last fetch", func(
			ctx SpecContext,
		) {
			repository := testutil.NewRepository()
			repository.Commit(tree(nil))
			e.connect(ctx, repository, "")
			MustSucceed(pull(ctx, unit.Pull{}))
			later := repository.Commit(files{channels: "1"})
			repository.Commit(files{channels: "2"})
			Expect(pull(ctx, unit.Pull{Commit: later})).To(SatisfyAll(
				HaveField("Commit", later),
				HaveField("Files", tree(files{channels: "1"})),
			))
		})

		It("Should fetch when the branch got a commit that the Core holds", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.GiveAnyCommit()
			repository.Commit(tree(files{rig + "/project.json": named("Rig")}))
			later := repository.CommitLost(files{rig + "/a.json": "1"})
			e.connect(ctx, repository, "")
			e.apply(ctx, p, later, rig)
			Expect(pull(ctx, unit.Pull{Project: p})).To(HaveField("Base", new(later)))
			repository.Git(nil, "update-ref", "HEAD", later)
			Expect(pull(ctx, unit.Pull{Project: p, Commit: later})).
				To(HaveField("Commit", later))
		})

		It("Should fail when the host refuses a commit that the Core lacks", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "")
			e.push(ctx, "main", "", tree(nil))
			Expect(pull(ctx, unit.Pull{
				Commit: "2175161a62710248f09740f07840553b47c89acf",
			})).Error().To(MatchError(ContainSubstring("127.0.0.1:9")))
		})

		It("Should not go back past the last commit of the unit", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			on := tree(files{rig + "/project.json": named("Rig")})
			first := e.push(ctx, "main", "", on)
			second := e.push(ctx, "main", first, lo.Assign(on, files{channels: "1"}))
			third := e.push(ctx, "main", second, lo.Assign(on, files{channels: "2"}))
			e.apply(ctx, p, second, rig)
			for _, noBase := range []bool{false, true} {
				Expect(pull(ctx, unit.Pull{
					Project: p, Commit: first, NoBase: noBase,
				})).Error().To(MatchError(impact.PlanChangedError{}))
			}
			for _, c := range []git.Hash{second, third} {
				Expect(pull(ctx, unit.Pull{Project: p, Commit: c})).
					To(HaveField("Commit", c))
			}
		})

		DescribeTable("Should not go back past a last commit that the Core lacks",
			func(ctx SpecContext, noBase bool) {
				p := create(ctx, "Rig")
				repository := testutil.NewRepository()
				first := repository.Commit(tree(files{
					rig + "/project.json": named("Rig"),
				}))
				e.connect(ctx, repository, "")
				MustSucceed(pull(ctx, unit.Pull{Project: p}))
				e.apply(ctx, p, repository.Commit(files{channels: "1"}), rig)
				Expect(pull(ctx, unit.Pull{
					Project: p, Commit: first, NoBase: noBase,
				})).Error().To(MatchError(impact.PlanChangedError{}))
			},
			Entry("with a base", false),
			Entry("with no base", true),
		)

		It("Should ignore a last commit that no branch holds", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.GiveAnyCommit()
			head := repository.Commit(tree(files{rig + "/project.json": named("Rig")}))
			e.connect(ctx, repository, "")
			MustSucceed(pull(ctx, unit.Pull{Project: p}))
			lost := repository.CommitLost(files{rig + "/a.json": "1"})
			e.apply(ctx, p, lost, rig)
			Expect(pull(ctx, unit.Pull{Project: p, Commit: head})).To(SatisfyAll(
				HaveField("Commit", head), HaveField("Base", new(lost)),
			))
		})

		It("Should ignore a last commit that it does not hold", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			on := tree(files{rig + "/project.json": named("Rig")})
			first := e.push(ctx, "main", "", on)
			e.push(ctx, "main", first, lo.Assign(on, files{channels: "1"}))
			Expect(e.push(ctx, "stand_3", "", on)).To(Equal(first))
			other := e.push(ctx, "stand_3", first, lo.Assign(on, files{channels: "2"}))
			e.apply(ctx, p, other, rig)
			Expect(pull(ctx, unit.Pull{Project: p, Commit: first})).To(SatisfyAll(
				HaveField("Commit", first), HaveField("Base", new(other)),
			))
		})

		It("Should refuse a folder with no tree", func(ctx SpecContext) {
			e.follow(ctx, "config")
			head := e.push(ctx, "main", "", tree(nil))
			Expect(pull(ctx, unit.Pull{Commit: head})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(
					`the branch "main" has no config/synnax.json`,
				)),
			))
		})

		It("Should refuse a branch with no commit", func(ctx SpecContext) {
			e.connect(ctx, testutil.NewRepository(), "")
			Expect(pull(ctx, unit.Pull{})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(`the branch "main" has no commit`)),
			))
		})

		It("Should fail when the host refuses", func(ctx SpecContext) {
			e.follow(ctx, "")
			e.push(ctx, "main", "", tree(nil))
			Expect(pull(ctx, unit.Pull{})).Error().
				To(MatchError(ContainSubstring("127.0.0.1:9")))
		})

		It("Should fail when the Core has no remote", func(ctx SpecContext) {
			Expect(pull(ctx, unit.Pull{})).Error().To(MatchError(query.ErrNotFound))
		})
	})
})
