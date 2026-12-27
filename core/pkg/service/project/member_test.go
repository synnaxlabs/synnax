// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createProject(ctx SpecContext) project.Project {
	GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return p
}

// createGroup creates a group under parent with scope and returns it.
func createGroup(
	ctx SpecContext,
	parent *resource.ID,
	scope resource.Type,
) group.Group {
	GinkgoHelper()
	g := group.Group{Name: uuid.New().String(), Parent: parent, Scope: scope}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

var _ = Describe("CheckMember", func() {
	It("Should accept a project", func() {
		Expect(project.CheckMember(new(uuid.New()))).To(Succeed())
	})

	It("Should reject no project", func() {
		Expect(project.CheckMember(nil)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("project: must belong to a project")),
		))
	})
})

var _ = Describe("SharedOwner", func() {
	p := project.Project{Key: uuid.New()}

	It("Should return the project of a file of a tree", func() {
		Expect(project.SharedOwner(p.ResourceID(), true)).To(Equal(&p.Key))
	})

	DescribeTable("Should return nil for a global item",
		func(parent resource.ID, tree bool) {
			Expect(project.SharedOwner(parent, tree)).To(BeNil())
		},
		Entry("of a tree with no parent", resource.ID{}, true),
		Entry("of a file of no tree", p.ResourceID(), false),
	)

	It("Should refuse a parent that is not a project", func() {
		label := resource.ID{Type: resource.TypeLabel, Key: "a"}
		Expect(project.SharedOwner(label, true)).Error().
			To(MatchError(ContainSubstring("parent")))
	})
})

var _ = Describe("ViewOwner", func() {
	p := project.Project{Key: uuid.New()}

	DescribeTable("Should return the project of the import", func(tree bool) {
		Expect(project.ViewOwner(p.ResourceID(), tree)).To(Equal(&p.Key))
	},
		Entry("for a file of a tree", true),
		Entry("for a file of no tree", false),
	)

	It("Should return nil for a file of a tree with no parent", func() {
		Expect(project.ViewOwner(resource.ID{}, true)).To(BeNil())
	})

	DescribeTable("Should refuse a parent",
		func(parent resource.ID, tree bool) {
			Expect(project.ViewOwner(parent, tree)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("parent")),
			))
		},
		Entry("that a file of no tree leaves out", resource.ID{}, false),
		Entry("that is not a project",
			resource.ID{Type: resource.TypeLabel, Key: "a"}, true),
	)
})

var _ = Describe("Follow", func() {
	// A schematic is a holder in a project, and a group with no parent is Core-wide.
	hold := func(ctx SpecContext) (resource.ID, project.Key) {
		GinkgoHelper()
		p := createProject(ctx)
		s := schematic.Schematic{Name: "Holder", Project: &p.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return schematicSvc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s.ResourceID(), p.Key
	}
	other, prev := uuid.New(), uuid.New()

	DescribeTable("Should return the project of the holder",
		func(ctx SpecContext, prev, next *project.Key) {
			holder, held := hold(ctx)
			Expect(project.Follow(ctx, db, holder, prev, next)).To(Equal(&held))
		},
		Entry("for a new record with no project", nil, nil),
		Entry("for a write that leaves the project", &prev, &prev),
	)

	It("Should accept a write that names the project of the holder", func(
		ctx SpecContext,
	) {
		holder, held := hold(ctx)
		Expect(project.Follow(ctx, db, holder, &prev, &held)).To(Equal(&held))
	})

	DescribeTable("Should refuse a write that leaves the project of the holder",
		func(ctx SpecContext, prev, next *project.Key) {
			holder, _ := hold(ctx)
			Expect(project.Follow(ctx, db, holder, prev, next)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"project: must be the project of schematic %s, which holds it",
					holder.Key,
				)),
			))
		},
		Entry("for a new record in another project", nil, &other),
		Entry("for a move to another project", &prev, &other),
		Entry("for a move out of every project", &prev, nil),
	)

	DescribeTable("Should return the project of the write with a Core-wide holder",
		func(ctx SpecContext, next *project.Key) {
			holder := createGroup(ctx, nil, resource.TypeRack).ResourceID()
			Expect(project.Follow(ctx, db, holder, &prev, next)).To(Equal(next))
		},
		Entry("in a project", &other),
		Entry("in no project", nil),
	)

	It("Should return the project of the write when the holder does not exist", func(
		ctx SpecContext,
	) {
		holder := resource.ID{Type: resource.TypeSchematic, Key: uuid.New().String()}
		Expect(project.Follow(ctx, db, holder, nil, &other)).To(Equal(&other))
	})

	It("Should return no project with the error of a failed read", func(
		ctx SpecContext,
	) {
		holder := resource.ID{Type: "unknown", Key: "1"}
		Expect(project.Follow(ctx, db, holder, nil, &other)).Error().
			To(MatchError(ContainSubstring(`no open table is named "unknown"`)))
	})
})

var _ = Describe("GroupProject", func() {
	It("Should return nil for a nil key", func(ctx SpecContext) {
		Expect(project.GroupProject(ctx, db, nil, resource.TypeSchematic)).To(BeNil())
	})

	It("Should return the project of a group under a project", func(ctx SpecContext) {
		p := createProject(ctx)
		g := createGroup(ctx, new(p.ResourceID()), resource.TypeProject)
		Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeSchematic)).
			To(Equal(&p.Key))
	})

	It("Should return the top project of a nested group", func(ctx SpecContext) {
		p := createProject(ctx)
		top := createGroup(ctx, new(p.ResourceID()), resource.TypeProject)
		g := createGroup(ctx, new(top.ResourceID()), resource.TypeProject)
		Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeSchematic)).
			To(Equal(&p.Key))
	})

	It(
		"Should return the project of a palette under a project",
		func(ctx SpecContext) {
			p := createProject(ctx)
			g := createGroup(ctx, new(p.ResourceID()), resource.TypeColor)
			Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeColor)).
				To(Equal(&p.Key))
		},
	)

	It("Should return nil for a Core-wide palette", func(ctx SpecContext) {
		g := createGroup(ctx, nil, resource.TypeColor)
		Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeColor)).To(BeNil())
	})

	It("Should refuse a group under no project", func(ctx SpecContext) {
		// The writer refuses such a group, so the spec stores it as a v0.62 Core did.
		g := group.Group{Key: uuid.New(), Name: "Folder", Scope: resource.TypeProject}
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &g)).
			To(Succeed())
		Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeSchematic)).Error().
			To(MatchError(ContainSubstring(
				"group: a schematic sits only in a group under a project",
			)))
	})

	It("Should refuse a group whose scope cannot hold the type", func(ctx SpecContext) {
		g := createGroup(ctx, nil, resource.TypeChannel)
		Expect(project.GroupProject(ctx, db, &g.Key, resource.TypeSchematic)).Error().
			To(MatchError(ContainSubstring(
				"group: a schematic cannot sit in a channel group",
			)))
	})
})

var _ = Describe("ValidateGroup", func() {
	It("Should accept a nil group", func(ctx SpecContext) {
		p := createProject(ctx)
		Expect(project.ValidateGroup(ctx, db, &p.Key, nil, resource.TypeLineplot)).
			To(Succeed())
	})

	It("Should accept a group in the project", func(ctx SpecContext) {
		p := createProject(ctx)
		g := createGroup(ctx, new(p.ResourceID()), resource.TypeProject)
		Expect(project.ValidateGroup(ctx, db, &p.Key, &g.Key, resource.TypeLineplot)).
			To(Succeed())
	})

	It("Should refuse a group in another project", func(ctx SpecContext) {
		p := createProject(ctx)
		other := createProject(ctx)
		g := createGroup(ctx, new(other.ResourceID()), resource.TypeProject)
		Expect(project.ValidateGroup(ctx, db, &p.Key, &g.Key, resource.TypeLineplot)).
			To(MatchError(ContainSubstring(fmt.Sprintf(
				"group: group %s is not in project %s",
				g.Key,
				p.Key,
			))))
	})

	It("Should refuse a group in a project for a global record", func(
		ctx SpecContext,
	) {
		g := createGroup(
			ctx, new(createProject(ctx).ResourceID()), resource.TypeProject,
		)
		Expect(project.ValidateGroup(ctx, db, nil, &g.Key, resource.TypeLineplot)).
			To(MatchError(ContainSubstring(fmt.Sprintf(
				"group: group %s is in a project", g.Key,
			))))
	})

	It("Should refuse a Core-wide palette", func(ctx SpecContext) {
		p := createProject(ctx)
		g := createGroup(ctx, nil, resource.TypeColor)
		Expect(project.ValidateGroup(ctx, db, &p.Key, &g.Key, resource.TypeColor)).
			To(MatchError(ContainSubstring(fmt.Sprintf(
				"group: group %s is not in project %s",
				g.Key,
				p.Key,
			))))
	})
})

var _ = Describe("TopParentProject", func() {
	It("Should return the project at the top", func() {
		k := uuid.New()
		Expect(project.TopParentProject(
			new(project.ResourceID(k)),
			resource.TypeSchematic,
		)).To(Equal(&k))
	})

	DescribeTable(
		"Should refuse a top parent that is not a project",
		func(top *resource.ID) {
			Expect(project.TopParentProject(top, resource.TypeSchematic)).Error().
				To(MatchError(ContainSubstring(
					"group: a schematic sits only in a group under a project",
				)))
		},
		Entry("no top parent", nil),
		Entry("a range", new(ranger.ResourceID(uuid.New()))),
	)

	It("Should return nil for a color with no top parent", func() {
		Expect(project.TopParentProject(nil, resource.TypeColor)).To(BeNil())
	})

	It("Should refuse a color whose top parent is not a project", func() {
		Expect(project.TopParentProject(
			new(ranger.ResourceID(uuid.New())),
			resource.TypeColor,
		)).Error().To(MatchError(ContainSubstring(
			"group: a color sits only in a group under a project",
		)))
	})

	It("Should refuse a project key that is not a UUID", func() {
		Expect(project.TopParentProject(
			&resource.ID{Type: resource.TypeProject, Key: "bad"},
			resource.TypeSchematic,
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Place", func() {
	var (
		p, other  project.Project
		g, otherG group.Group
		placeType = func(
			ctx SpecContext,
			t resource.Type,
			prev, next project.Placement,
		) (project.Placement, []patch.Action, error) {
			return project.Place(
				ctx,
				db,
				t,
				prev,
				next,
				func(s patch.Set) patch.Action { return s },
				func(r patch.Remove) patch.Action { return r },
			)
		}
		placements = func(
			ctx SpecContext,
			prev, next project.Placement,
		) (project.Placement, []patch.Action, error) {
			return placeType(ctx, resource.TypeLineplot, prev, next)
		}
	)
	BeforeEach(func(ctx SpecContext) {
		p, other = createProject(ctx), createProject(ctx)
		g = createGroup(ctx, new(p.ResourceID()), resource.TypeProject)
		otherG = createGroup(ctx, new(other.ResourceID()), resource.TypeProject)
	})

	It("Should keep a placement that the edit does not change", func(ctx SpecContext) {
		at := project.Placement{Group: &g.Key, Project: &p.Key}
		placed, added := MustSucceed2(placements(ctx, at, at))
		Expect(placed).To(Equal(at))
		Expect(added).To(BeEmpty())
	})

	It("Should keep the project of a move into a group in it", func(ctx SpecContext) {
		next := project.Placement{Group: &g.Key, Project: &p.Key}
		placed, added := MustSucceed2(
			placements(ctx, project.Placement{Project: &p.Key}, next),
		)
		Expect(placed).To(Equal(next))
		Expect(added).To(BeEmpty())
	})

	It(
		"Should set the project of a move into a group of another project",
		func(ctx SpecContext) {
			placed, added := MustSucceed2(placements(
				ctx,
				project.Placement{Group: &g.Key, Project: &p.Key},
				project.Placement{Group: &otherG.Key, Project: &p.Key},
			))
			Expect(placed).To(Equal(
				project.Placement{Group: &otherG.Key, Project: &other.Key},
			))
			Expect(added).To(Equal([]patch.Action{
				patch.Set{Path: []string{"project"}, Value: other.Key},
			}))
		},
	)

	It(
		"Should set the project of the group when an edit moves both",
		func(ctx SpecContext) {
			placed, added := MustSucceed2(placements(
				ctx,
				project.Placement{Project: &p.Key},
				project.Placement{Group: &otherG.Key, Project: &p.Key},
			))
			Expect(placed.Project).To(Equal(&other.Key))
			Expect(added).To(Equal([]patch.Action{
				patch.Set{Path: []string{"project"}, Value: other.Key},
			}))
		},
	)

	It("Should keep the project of a move out of a group", func(ctx SpecContext) {
		next := project.Placement{Project: &p.Key}
		placed, added := MustSucceed2(placements(
			ctx,
			project.Placement{Group: &g.Key, Project: &p.Key},
			next,
		))
		Expect(placed).To(Equal(next))
		Expect(added).To(BeEmpty())
	})

	It(
		"Should remove the group of a move into another project",
		func(ctx SpecContext) {
			placed, added := MustSucceed2(placements(
				ctx,
				project.Placement{Group: &g.Key, Project: &p.Key},
				project.Placement{Group: &g.Key, Project: &other.Key},
			))
			Expect(placed).To(Equal(project.Placement{Project: &other.Key}))
			Expect(added).To(Equal([]patch.Action{patch.Remove{Key: "group"}}))
		},
	)

	It(
		"Should add nothing to a move into another project with no group",
		func(ctx SpecContext) {
			next := project.Placement{Project: &other.Key}
			placed, added := MustSucceed2(
				placements(ctx, project.Placement{Project: &p.Key}, next),
			)
			Expect(placed).To(Equal(next))
			Expect(added).To(BeEmpty())
		},
	)

	Context("a record that can be Core-wide", func() {
		var projectPalette, corePalette group.Group
		BeforeEach(func(ctx SpecContext) {
			projectPalette = createGroup(ctx, new(p.ResourceID()), resource.TypeColor)
			corePalette = createGroup(ctx, nil, resource.TypeColor)
		})
		DescribeTable(
			"Should follow its group between the project and the Core-wide part",
			func(
				ctx SpecContext,
				move func() (prev, next, want project.Placement, added []patch.Action),
			) {
				prev, next, want, wantAdded := move()
				placed, added := MustSucceed2(
					placeType(ctx, resource.TypeColor, prev, next),
				)
				Expect(placed).To(Equal(want))
				Expect(added).To(Equal(wantAdded))
			},
			Entry("into a palette of a project", func() (
				prev, next, want project.Placement, added []patch.Action,
			) {
				at := project.Placement{Group: &projectPalette.Key, Project: &p.Key}
				return project.Placement{Group: &corePalette.Key},
					project.Placement{Group: &projectPalette.Key},
					at,
					[]patch.Action{
						patch.Set{Path: []string{"project"}, Value: p.Key},
					}
			}),
			Entry("into a Core-wide palette", func() (
				prev, next, want project.Placement, added []patch.Action,
			) {
				return project.Placement{Group: &projectPalette.Key, Project: &p.Key},
					project.Placement{Group: &corePalette.Key, Project: &p.Key},
					project.Placement{Group: &corePalette.Key},
					[]patch.Action{patch.Remove{Key: "project"}}
			}),
			Entry("between Core-wide palettes", func() (
				prev, next, want project.Placement, added []patch.Action,
			) {
				at := project.Placement{Group: &corePalette.Key}
				return project.Placement{}, at, at, nil
			}),
			Entry("out of its project", func() (
				prev, next, want project.Placement, added []patch.Action,
			) {
				return project.Placement{Group: &projectPalette.Key, Project: &p.Key},
					project.Placement{Group: &projectPalette.Key},
					project.Placement{},
					[]patch.Action{patch.Remove{Key: "group"}}
			}),
			Entry("into a project from a Core-wide palette", func() (
				prev, next, want project.Placement, added []patch.Action,
			) {
				return project.Placement{Group: &corePalette.Key},
					project.Placement{Group: &corePalette.Key, Project: &p.Key},
					project.Placement{Project: &p.Key},
					[]patch.Action{patch.Remove{Key: "group"}}
			}),
		)
	})

	It("Should refuse a group that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(placements(
			ctx,
			project.Placement{Project: &p.Key},
			project.Placement{Group: &missing, Project: &p.Key},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", missing)),
		))
	})

	It("Should refuse a move into the zero group", func(ctx SpecContext) {
		Expect(placements(
			ctx,
			project.Placement{Project: &p.Key},
			project.Placement{Group: new(uuid.Nil()), Project: &p.Key},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", uuid.Nil())),
		))
	})
})
