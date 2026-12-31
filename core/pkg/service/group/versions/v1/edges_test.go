// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var rootID = resource.ID{Type: resource.TypeBuiltin, Key: "root"}

func parentOf(from, to resource.ID) ontology.Relationship {
	return ontology.Relationship{
		From: from,
		Type: ontology.RelationshipTypeParentOf,
		To:   to,
	}
}

func createEdges(ctx context.Context, db *gorp.DB, edges ...ontology.Relationship) {
	GinkgoHelper()
	Expect(gorp.NewCreate[string, *ontology.Relationship]().
		Entries(new(lo.ToSlicePtr(edges))).
		Exec(ctx, db)).To(Succeed())
}

func edges(ctx context.Context, db *gorp.DB) []ontology.Relationship {
	GinkgoHelper()
	var out []ontology.Relationship
	Expect(gorp.BindValues(gorp.NewRetrieve[string, *ontology.Relationship](), &out).
		Exec(ctx, db)).To(Succeed())
	return out
}

func groupID(k uuid.UUID) resource.ID {
	return resource.ID{Type: resource.TypeGroup, Key: k.String()}
}

var _ = Describe("ParentMigration", func() {
	var (
		db       *gorp.DB
		channels = uuid.New()
		users    = uuid.New()
		a        = uuid.MustParse("ffffffff-ffff-4fff-bfff-ffffffffffff")
		b        = uuid.MustParse("00000000-0000-4000-8000-000000000001")
		inUsers  = uuid.New()
		ranges   = uuid.New()
		inRanges = uuid.New()
		inProj   = uuid.New()
		inRack   = uuid.New()
		nested   = uuid.New()
		orphan   = uuid.New()
		implied  = uuid.New()
		inImpl   = uuid.New()
		mixed    = uuid.New()
		unknown  = uuid.New()
		inUnkn   = uuid.New()
		inWs     = uuid.New()
		wsRoot   = uuid.New()
		inWsRoot = uuid.New()
		ofWs     = uuid.New()
		tasks    = uuid.New()
		inTasks  = uuid.New()
		ws       = uuid.New().String()
		channel  = resource.ID{Type: resource.TypeChannel, Key: "1"}
		twoGrps  = resource.ID{Type: resource.TypeChannel, Key: "2"}
		schem    = resource.ID{Type: resource.TypeSchematic, Key: uuid.New().String()}
		rootTask = resource.ID{Type: resource.TypeTask, Key: uuid.New().String()}
		task     = resource.ID{Type: resource.TypeTask, Key: uuid.New().String()}
		rng      = resource.ID{Type: resource.TypeRange, Key: uuid.New().String()}
		subProj  = resource.ID{Type: resource.TypeProject, Key: uuid.New().String()}
		members  = []ontology.Relationship{
			parentOf(groupID(channels), channel),
			parentOf(groupID(inImpl), channel),
			parentOf(groupID(mixed), channel),
			parentOf(groupID(mixed), schem),
			parentOf(groupID(inUnkn), schem),
			parentOf(groupID(ofWs), resource.ID{Type: "workspace", Key: ws}),
			parentOf(groupID(inProj), channel),
			parentOf(groupID(a), twoGrps),
			parentOf(groupID(b), twoGrps),
			parentOf(groupID(tasks), rootTask),
			parentOf(groupID(inTasks), task),
			parentOf(groupID(inRanges), rng),
			parentOf(groupID(nested), subProj),
			parentOf(groupID(ofWs), subProj),
		}
		project  = resource.ID{Type: resource.TypeProject, Key: uuid.New().String()}
		rack     = resource.ID{Type: resource.TypeRack, Key: "65537"}
		toProj   = parentOf(rootID, project)
		toRanges = parentOf(rootID, groupID(ranges))
		inRange  = parentOf(groupID(ranges), groupID(inRanges))
		groups   map[uuid.UUID]v1.Group
		logs     *observer.ObservedLogs
	)

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		names := map[uuid.UUID]string{
			channels: "Channels", users: "Users", a: "A", b: "B", inUsers: "In Users",
			inProj: "In Project", inRack: "In Rack", nested: "Nested", orphan: "Orphan",
			ranges: "Ranges", inRanges: "In Ranges", implied: "Implied",
			inImpl: "In Implied", mixed: "Mixed", unknown: "Unknown",
			inUnkn: "In Unknown", inWs: "In Workspace", wsRoot: "Workspaces",
			inWsRoot: "In Workspaces", ofWs: "Of Workspaces", tasks: "Tasks",
			inTasks: "Task Folder",
		}
		for k, name := range names {
			g := v0.Group{Key: k, Name: name}
			Expect(gorp.NewCreate[v0.Key, *v0.Group]().Entry(&g).Exec(ctx, db)).
				To(Succeed())
		}
		createEdges(ctx, db,
			parentOf(rootID, groupID(channels)),
			parentOf(rootID, groupID(users)),
			parentOf(groupID(channels), groupID(a)),
			parentOf(groupID(a), groupID(b)),
			parentOf(groupID(users), groupID(inUsers)),
			parentOf(project, groupID(inProj)),
			parentOf(rack, groupID(inRack)),
			parentOf(groupID(inProj), groupID(nested)),
			parentOf(groupID(implied), groupID(inImpl)),
			parentOf(rootID, groupID(unknown)),
			parentOf(groupID(unknown), groupID(inUnkn)),
			parentOf(resource.ID{Type: "workspace", Key: ws}, groupID(inWs)),
			parentOf(rootID, groupID(wsRoot)),
			parentOf(groupID(wsRoot), groupID(inWsRoot)),
			parentOf(rootID, groupID(tasks)),
			parentOf(groupID(tasks), groupID(inTasks)),
			toProj,
			toRanges,
			inRange,
		)
		createEdges(ctx, db, members...)
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
			DB:              db,
			Namespace:       "group",
			Migrations:      []gorp.Migration{v1.Migration, v1.ParentMigration},
		})).To(Succeed())
		var out []v1.Group
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Group](), &out).Exec(ctx, db),
		).
			To(Succeed())
		groups = make(map[uuid.UUID]v1.Group, len(out))
		for _, g := range out {
			groups[g.Key] = g
		}
	})

	DescribeTable("Should derive the scope and parent of each group",
		func(key *uuid.UUID, scope resource.Type, parent func() *resource.ID) {
			g := groups[*key]
			Expect(g.Scope).To(Equal(scope))
			Expect(g.Parent).To(Equal(parent()))
		},
		Entry("a built-in root", &channels, resource.TypeBuiltin, func() *resource.ID {
			return nil
		}),
		Entry("a group under a built-in root", &a, resource.TypeChannel,
			func() *resource.ID { return nil }),
		Entry("a group under a group", &b, resource.TypeChannel,
			func() *resource.ID { return new(groupID(a)) }),
		Entry("a group under a root with no scope", &inUsers, resource.TypeBuiltin,
			func() *resource.ID { return nil }),
		Entry("a group under a project", &inProj, resource.TypeProject,
			func() *resource.ID { return &project }),
		Entry("a group under a rack", &inRack, resource.TypeDevice,
			func() *resource.ID { return &rack }),
		Entry("a group under a project group", &nested, resource.TypeProject,
			func() *resource.ID { return new(groupID(inProj)) }),
		Entry("a group with no parent edge and no members", &orphan,
			resource.TypeBuiltin, func() *resource.ID { return nil }),
		Entry("a group with no parent edge whose members imply a scope", &implied,
			resource.TypeChannel, func() *resource.ID { return nil }),
		Entry("a group under a group placed by its members", &inImpl,
			resource.TypeChannel, func() *resource.ID { return new(groupID(implied)) }),
		Entry("a group whose members imply two scopes", &mixed, resource.TypeBuiltin,
			func() *resource.ID { return nil }),
		Entry("a root with an unknown name", &unknown, resource.TypeBuiltin,
			func() *resource.ID { return nil }),
		Entry("a group under an unknown root", &inUnkn, resource.TypeProject,
			func() *resource.ID { return nil }),
		Entry("a group under the legacy range root", &inRanges, resource.TypeBuiltin,
			func() *resource.ID { return nil }),
		Entry("a group under a workspace", &inWs, resource.TypeProject,
			func() *resource.ID {
				return &resource.ID{Type: resource.TypeProject, Key: ws}
			}),
		Entry("a group under the legacy workspace root", &inWsRoot,
			resource.TypeProject, func() *resource.ID { return nil }),
		Entry("a group whose members are workspaces", &ofWs, resource.TypeProject,
			func() *resource.ID { return nil }),
		Entry("a group of tasks", &inTasks, resource.TypeBuiltin,
			func() *resource.ID { return nil }),
	)

	It("Should log each membership that the member migrations drop", func() {
		dropped := func(g uuid.UUID, name string, member resource.ID) map[string]any {
			return map[string]any{
				"group":      g.String(),
				"group_name": name,
				"member":     member.String(),
			}
		}
		logged := logs.FilterMessage(
			"dropped a member from a group that cannot hold it",
		).All()
		got := make([]map[string]any, len(logged))
		for i, e := range logged {
			got[i] = e.ContextMap()
		}
		Expect(got).To(ConsistOf(
			dropped(mixed, "Mixed", channel),
			dropped(mixed, "Mixed", schem),
			dropped(inProj, "In Project", channel),
			dropped(b, "B", twoGrps),
			dropped(inTasks, "Task Folder", task),
		))
	})

	It(
		"Should keep a member of several groups only in the first group by name",
		func(ctx SpecContext) {
			Expect(edges(ctx, db)).To(ContainElement(parentOf(groupID(a), twoGrps)))
			Expect(edges(ctx, db)).ToNot(ContainElement(parentOf(groupID(b), twoGrps)))
		},
	)

	It(
		"Should keep a pinned group out of the pick by name",
		func(ctx SpecContext) {
			Expect(edges(ctx, db)).To(ContainElements(
				parentOf(groupID(nested), subProj),
				parentOf(groupID(ofWs), subProj),
			))
		},
	)

	It("Should stage each removal with the name of its group", func(ctx SpecContext) {
		var removals []v1.Removal
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			removals, err = v1.RetrieveRemovals(ctx, tx)
			return err
		})).To(Succeed())
		Expect(removals).To(ConsistOf(
			v1.Removal{
				Group:     mixed,
				GroupName: "Mixed",
				Member:    channel,
				Reason:    v1.RemovedWithGroup,
			},
			v1.Removal{
				Group:     mixed,
				GroupName: "Mixed",
				Member:    schem,
				Reason:    v1.RemovedWithGroup,
			},
			v1.Removal{
				Group:     inProj,
				GroupName: "In Project",
				Member:    channel,
				Reason:    v1.RemovedUnheld,
			},
			v1.Removal{
				Group:     b,
				GroupName: "B",
				Member:    twoGrps,
				Reason:    v1.RemovedDuplicate,
			},
			v1.Removal{
				Group:     inTasks,
				GroupName: "Task Folder",
				Member:    task,
				Reason:    v1.RemovedWithGroup,
			},
		))
	})

	It(
		"Should delete the parent edges into groups and the overruled memberships",
		func(ctx SpecContext) {
			var parentEdges []ontology.Relationship
			for _, e := range edges(ctx, db) {
				if e.Type == ontology.RelationshipTypeParentOf {
					parentEdges = append(parentEdges, e)
				}
			}
			kept := slices.DeleteFunc(
				slices.Clone(members),
				func(e ontology.Relationship) bool {
					return e == parentOf(groupID(b), twoGrps)
				},
			)
			Expect(parentEdges).To(ConsistOf(
				append([]ontology.Relationship{toProj, toRanges, inRange}, kept...),
			))
		},
	)
})

var _ = Describe("The chain of a group", func() {
	var (
		r            = resource.ID{Type: resource.TypeRack, Key: "65537"}
		outer, inner = groupID(uuid.New()), groupID(uuid.New())
		parents      = map[string]*resource.ID{outer.Key: &r, inner.Key: &outer}
	)

	Describe("TopParent", func() {
		It("Should return the parent at the top of the chain", func() {
			Expect(MustBeOK(v1.TopParent(&inner, parents))).To(Equal(r))
		})

		DescribeTable(
			"Should return false when the chain has no top",
			func(parent *resource.ID, parents map[string]*resource.ID) {
				_, ok := v1.TopParent(parent, parents)
				Expect(ok).To(BeFalse())
			},
			Entry("for a group with no parent", nil, parents),
			Entry(
				"when a parent group does not exist",
				new(groupID(uuid.New())),
				parents,
			),
			Entry("for a cycle", &inner, map[string]*resource.ID{
				outer.Key: &inner, inner.Key: &outer,
			}),
		)
	})

	DescribeTable(
		"Pinned",
		func(t resource.Type, parent *resource.ID, pinned bool) {
			Expect(v1.Pinned(t, parent, parents)).To(Equal(pinned))
		},
		Entry(
			"Should be true for a rack under a rack",
			resource.TypeRack,
			&inner,
			true,
		),
		Entry("Should be false for a rack at the top", resource.TypeRack, nil, false),
		Entry(
			"Should be false for a device under a rack",
			resource.TypeDevice, &inner, false,
		),
	)

	DescribeTable("MemberScope", func(t, scope resource.Type) {
		Expect(v1.MemberScope(t)).To(Equal(scope))
	},
		Entry("Should be the scope that holds the type",
			resource.TypeSchematic, resource.TypeProject),
		Entry("Should be empty for a type that no group holds",
			resource.TypeUser, resource.Type("")),
	)
})
