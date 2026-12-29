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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ReadRestore", func() {
	const (
		format   = "synnax.json"
		channels = "channels/pumps.json"
		rig      = "projects/rig"
	)
	var (
		e   *env
		svc *unit.Service
	)
	header := func(name string) string { return `{"name": "` + name + `"}` }
	// rigTree is a tree in folder with the project Rig and one global file.
	rigTree := func(folder string) files {
		return files{
			folder + format:                "{}",
			folder + channels:              "1",
			folder + rig + "/project.json": header("Rig"),
		}
	}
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
	// only allows the projects of keys, as a role with rights on single projects does.
	only := func(keys ...project.Key) func(project.Key) bool {
		return func(k project.Key) bool { return slices.Contains(keys, k) }
	}
	read := func(ctx context.Context, r unit.Restore) (unit.Restorable, error) {
		return svc.ReadRestore(ctx, r, func(project.Key) bool { return true })
	}

	Describe("The unit", func() {
		It("Should be the project below the folder that the Core follows", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "config")
			old := e.push(ctx, "main", "", rigTree("config/"))
			Expect(read(ctx, unit.Restore{Project: p, Commit: old})).To(SatisfyAll(
				HaveField("Folder", "config/"+rig),
				HaveField("Path", rig),
				HaveField("Project", p),
				HaveField("Commit", old),
				HaveField("Files", files{
					format: "{}", rig + "/project.json": header("Rig"),
				}),
			))
		})

		It("Should be the Global tier for no project and no folder", func(
			ctx SpecContext,
		) {
			e.follow(ctx, "config")
			old := e.push(ctx, "main", "", rigTree("config/"))
			Expect(read(ctx, unit.Restore{Commit: old})).To(SatisfyAll(
				HaveField("Folder", "config"),
				HaveField("Path", ""),
				HaveField("Project", BeNil()),
				HaveField("Files", files{format: "{}", channels: "1"}),
			))
		})

		DescribeTable("Should be the one of the folder where the tree was then",
			func(ctx SpecContext, was, folder, at string, content files) {
				e.follow(ctx, "config")
				old := e.push(ctx, "main", "", rigTree(was))
				Expect(read(ctx, unit.Restore{Folder: &folder, Commit: old})).To(
					SatisfyAll(
						HaveField("Folder", folder),
						HaveField("Path", at),
						HaveField("Files", content),
					),
				)
			},
			Entry("for a project at the root", "", rig, rig, files{
				format: "{}", rig + "/project.json": header("Rig"),
			}),
			Entry("for a project in a folder", "stands/a/", "stands/a/"+rig, rig, files{
				format: "{}", rig + "/project.json": header("Rig"),
			}),
			Entry("for the Global tier at the root", "", "", "", files{
				format: "{}", channels: "1",
			}),
			Entry("for the Global tier in a folder", "stands/a/", "stands/a", "", files{
				format: "{}", channels: "1",
			}),
		)

		It("Should be a new project for the folder of a project alone", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			e.apply(ctx, p, old, rig)
			Expect(read(ctx, unit.Restore{Folder: new(rig), Commit: old})).To(
				SatisfyAll(
					HaveField("Path", rig),
					HaveField("Project", BeNil()),
					HaveField("Last", BeNil()),
					HaveField("Base", BeNil()),
				),
			)
		})

		DescribeTable(
			"Should fail when no project of the caller applied from it",
			func(ctx SpecContext, name string, applied bool, r unit.Restore, picks bool) {
				hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
				e.follow(ctx, "")
				r.Commit = e.push(ctx, "main", "", files{
					format: "{}", rig + "/project.json": header(name),
				})
				if applied {
					e.apply(ctx, hidden, r.Commit, rig)
				}
				if picks {
					r.Project = own
				}
				Expect(svc.ReadRestore(ctx, r, only(*own))).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(hidden.String()))),
				))
				Expect(read(ctx, r)).To(HaveField("Path", rig))
			},
			Entry("but a hidden one did, for a new project",
				"Rig", true, unit.Restore{Folder: new(rig)}, false),
			Entry("but a hidden one did, for another project",
				"Rig", true, unit.Restore{Folder: new(rig)}, true),
			Entry("and it has the name of a hidden one",
				"Rig", false, unit.Restore{Folder: new(rig)}, true),
			Entry("and the restore finds it by the name of theirs",
				"Stand", false, unit.Restore{}, true),
		)

		DescribeTable("Should fail for the old folder of a hidden project",
			func(ctx SpecContext, picks bool) {
				hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
				e.follow(ctx, "")
				old := e.push(ctx, "main", "", files{
					format: "{}", rig + "/project.json": header("Pump"),
				})
				moved := e.push(ctx, "main", old, files{
					format: "{}", "projects/valve/project.json": header("Rig"),
				})
				e.apply(ctx, hidden, moved, "projects/valve")
				r := unit.Restore{Folder: new(rig), Commit: old}
				if picks {
					r.Project = own
				}
				Expect(svc.ReadRestore(ctx, r, only(*own))).Error().
					To(MatchError(access.ErrDenied))
			},
			Entry("for a new project", false),
			Entry("for another project", true),
		)

		It("Should fail for the same folder in another tree of the repository", func(
			ctx SpecContext,
		) {
			own := create(ctx, "Rig")
			e.follow(ctx, "stands/a")
			head := e.push(ctx, "main", "", lo.Assign(
				rigTree("stands/a/"), rigTree("stands/b/"),
			))
			e.apply(ctx, own, head, rig)
			restore := func(folder string) (unit.Restorable, error) {
				return svc.ReadRestore(ctx, unit.Restore{
					Project: own, Folder: &folder, Commit: head,
				}, only(*own))
			}
			Expect(restore("stands/a/" + rig)).To(HaveField("Path", rig))
			Expect(restore("stands/b/" + rig)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("stands/b/"+rig)),
			))
		})

		It("Should be the one that also applied from it as a hidden one did", func(
			ctx SpecContext,
		) {
			hidden, own := create(ctx, "Rig"), create(ctx, "Stand")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			e.apply(ctx, hidden, old, rig)
			e.apply(ctx, own, old, rig)
			Expect(svc.ReadRestore(
				ctx,
				unit.Restore{Project: own, Folder: new(rig), Commit: old},
				only(*own),
			)).To(HaveField("Path", rig))
		})
	})

	Describe("The commit", func() {
		It("Should be one that is on no branch", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			head := e.push(ctx, "main", "", rigTree(""))
			other := e.push(ctx, "stand_3", "", lo.Assign(rigTree(""), files{
				rig + "/logs/events.json": "1",
			}))
			Expect(other).ToNot(Equal(head))
			Expect(read(ctx, unit.Restore{Project: p, Commit: other})).To(HaveField(
				"Files", HaveKeyWithValue(rig+"/logs/events.json", "1"),
			))
		})

		It("Should come from the host when the Core lacks it", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			repository.GiveAnyCommit()
			repository.Commit(rigTree(""))
			lost := repository.CommitLost(files{rig + "/logs/events.json": "1"})
			e.connect(ctx, repository, "")
			Expect(read(ctx, unit.Restore{Project: p, Commit: lost})).To(HaveField(
				"Files", HaveKeyWithValue(rig+"/logs/events.json", "1"),
			))
		})

		It("Should fail when the host does not give it", func(ctx SpecContext) {
			repository := testutil.NewRepository()
			repository.Commit(rigTree(""))
			lost := repository.CommitLost(files{channels: "2"})
			e.connect(ctx, repository, "")
			Expect(read(ctx, unit.Restore{Commit: lost})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("the Core lacks "+lost)),
				MatchError(ContainSubstring("The host does not give this commit")),
			))
		})

		It("Should be required", func(ctx SpecContext) {
			Expect(read(ctx, unit.Restore{})).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("The base", func() {
		It("Should be the last commit of the unit", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			head := e.push(ctx, "main", old, lo.Assign(rigTree(""), files{
				rig + "/logs/events.json": "1",
			}))
			e.apply(ctx, p, head, rig)
			Expect(read(ctx, unit.Restore{Project: p, Commit: old})).To(SatisfyAll(
				HaveField("Commit", old),
				HaveField("Base", new(head)),
				HaveField("BaseFiles", HaveKey(rig+"/logs/events.json")),
				HaveField("Files", Not(HaveKey(rig+"/logs/events.json"))),
			))
		})

		It("Should fail when the Core cannot read it", func(ctx SpecContext) {
			p := create(ctx, "Rig")
			repository := testutil.NewRepository()
			head := repository.Commit(rigTree(""))
			lost := repository.CommitLost(files{rig + "/logs/events.json": "1"})
			e.connect(ctx, repository, "")
			e.apply(ctx, p, lost, rig)
			MustSucceed(e.GitRemote.Followed(ctx))
			Expect(read(ctx, unit.Restore{Project: p, Commit: head})).Error().To(
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("the Core lacks "+lost)),
					MatchError(ContainSubstring("Pull the unit with no base first")),
				),
			)
		})
	})

	Describe("What it refuses", func() {
		DescribeTable("Should refuse a folder that is not the one of a unit",
			func(ctx SpecContext, folder, message string) {
				e.follow(ctx, "")
				old := e.push(ctx, "main", "", lo.Assign(rigTree(""), files{
					"stands/rig/project.json": header("Rig"),
				}))
				Expect(
					read(ctx, unit.Restore{Folder: &folder, Commit: old}),
				).Error().
					To(
						SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(message)),
						),
					)
			},
			Entry("with no file", "projects/pump", "holds neither a project nor"),
			Entry("inside a unit", "channels", "holds neither a project nor"),
			Entry(
				"of a project outside the folder of the projects",
				"stands/rig", "holds neither a project nor",
			),
			Entry("above the root", "../rig", "is not a path from the root"),
			Entry("from the root of the disk", "/"+rig, "is not a path from the root"),
			Entry("with a slash at its end", rig+"/", "is not a path from the root"),
			Entry("that is a dot", ".", "is not a path from the root"),
		)

		It("Should refuse the folder of the Global tier for a project", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			Expect(read(ctx, unit.Restore{
				Project: p, Folder: new(""), Commit: old,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("holds the Global tier")),
			))
		})

		It("Should fail for a commit with no tree in the folder", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Rig")
			e.follow(ctx, "config")
			old := e.push(ctx, "main", "", rigTree(""))
			Expect(read(ctx, unit.Restore{Project: p, Commit: old})).Error().To(
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("has no config/"+format)),
				),
			)
		})

		It("Should fail for a commit with no folder of the project", func(
			ctx SpecContext,
		) {
			p := create(ctx, "Stand")
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			Expect(read(ctx, unit.Restore{Project: p, Commit: old})).Error().To(
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring(`no folder of the project "Stand"`)),
				),
			)
			Expect(read(ctx, unit.Restore{
				Project: p, Folder: new(rig), Commit: old,
			})).To(SatisfyAll(HaveField("Project", p), HaveField("Path", rig)))
		})

		It("Should fail for a project that does not exist", func(ctx SpecContext) {
			e.follow(ctx, "")
			old := e.push(ctx, "main", "", rigTree(""))
			Expect(read(ctx, unit.Restore{Project: new(uuid.New()), Commit: old})).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should fail when the Core has no remote", func(ctx SpecContext) {
			Expect(read(ctx, unit.Restore{Commit: git.Hash("3b4fcf4924")})).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
