// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type channelMoves = svctestutil.Moves[
	channel.Key, *channel.Channel, channel.Action, moveWriter,
]

// moveWriter gives a channel.Writer the methods that the move specs call.
type moveWriter struct{ channel.Writer }

func (w moveWriter) Create(ctx context.Context, c *channel.Channel) error {
	return w.Writer.Create(ctx, c)
}

func (w moveWriter) Delete(ctx context.Context, keys ...channel.Key) error {
	for _, k := range keys {
		if err := w.Writer.Delete(ctx, k, false); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("Moves", func() {
	var (
		db       *gorp.DB
		groups   *group.Service
		projects *project.Service
		svc      *channel.Service
		proj     project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		var cfg channel.ServiceConfig
		cfg, groups = serviceConfig(ctx, node, db)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(channel.OpenService(ctx, cfg))
		proj = project.Project{Name: "stand_3"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})
	set := func(path string, value any) channel.Action {
		return channel.NewSetAction(
			channel.SetPayload{Path: []string{path}, Value: value},
		)
	}
	remove := func(key string) channel.Action {
		return channel.NewRemoveAction(channel.RemovePayload{Key: key})
	}
	moves := func() channelMoves {
		return channelMoves{
			DB:        db,
			Groups:    groups,
			Projects:  projects,
			Project:   proj.Key,
			NewWriter: func(tx gorp.Tx) moveWriter { return moveWriter{svc.NewWriter(tx)} },
			New: func(name string, p project.Key) *channel.Channel {
				return &channel.Channel{
					Handle: name, DataType: telem.Float32T, Virtual: true, Project: &p,
				}
			},
			// A channel that names a project beside its group fails when the group is
			// not in it, so the entry names only its group.
			NewInGroup: func(
				name string,
				g group.Key,
				_ *project.Key,
			) *channel.Channel {
				return &channel.Channel{
					Handle: name, DataType: telem.Float32T, Virtual: true, Group: &g,
				}
			},
			Retrieve: func(
				ctx context.Context,
				snap gorp.Snapshot,
				key channel.Key,
			) (*channel.Channel, error) {
				var c channel.Channel
				if err := svc.NewRetrieve().
					Where(channel.MatchKeys(key)).
					Entry(&c).
					Exec(ctx, snap); err != nil {
					return nil, err
				}
				return &c, nil
			},
			Location: func(c *channel.Channel) (*group.Key, *project.Key) {
				return c.Group, c.Project
			},
			SetGroup:   func(g group.Key) channel.Action { return set("group", g) },
			SetProject: func(p project.Key) channel.Action { return set("project", p) },
			SetName: func(name string) channel.Action {
				return channel.NewSetAction(
					channel.SetPayload{Path: []string{"handle"}, Value: name},
				)
			},
			Resource: resource.TypeChannel,
			HasGroup: func(
				ctx context.Context,
				snap gorp.Snapshot,
				keys []channel.Key,
				grouped bool,
			) ([]*channel.Channel, error) {
				var channels []channel.Channel
				err := svc.NewRetrieve().
					Where(channel.MatchKeys(keys...)).
					Where(channel.MatchHasGroup(grouped)).
					Entries(&channels).
					Exec(ctx, snap)
				return lo.ToSlicePtr(channels), err
			},
			OnAction:      svc.Actions().OnChange,
			MoveGroups:    svc.MoveGroups,
			RemoveGroup:   remove("group"),
			RemoveProject: remove("project"),
		}
	}

	svctestutil.DescribeAppliedMoves("channel", "channels", moves)
	svctestutil.ItKeepsConcurrentMoves("channel", moves)

	Describe("Place", func() {
		var pressure group.Group
		BeforeEach(func(ctx SpecContext) {
			pressure = group.Group{
				Name:   UniqueChannelName(),
				Scope:  resource.TypeChannel,
				Parent: new(proj.ResourceID()),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &pressure)
			})).To(Succeed())
		})
		at := func(g *group.Key, p *project.Key) channel.Channel {
			return channel.Channel{
				Handle: "pt_01", DataType: telem.Float32T, Virtual: true,
				RawKey: channel.FreeKey, Group: g, Project: p,
			}
		}

		It("Should add the project of the folder that the edit names", func(
			ctx SpecContext,
		) {
			placed, added := MustSucceed2(
				svc.Place(ctx, db, at(nil, nil), at(&pressure.Key, nil)),
			)
			Expect(placed).To(Equal(at(&pressure.Key, &proj.Key)))
			Expect(added).To(ConsistOf(set("project", proj.Key)))
		})

		It("Should remove the folder when the edit names another project", func(
			ctx SpecContext,
		) {
			placed, added := MustSucceed2(svc.Place(
				ctx, db, at(&pressure.Key, &proj.Key), at(&pressure.Key, nil),
			))
			Expect(placed).To(Equal(at(nil, nil)))
			Expect(added).To(ConsistOf(remove("group")))
		})

		It("Should add nothing to an edit that moves nothing", func(ctx SpecContext) {
			ch := at(&pressure.Key, &proj.Key)
			placed, added := MustSucceed2(svc.Place(ctx, db, ch, ch))
			Expect(placed).To(Equal(ch))
			Expect(added).To(BeEmpty())
		})

		It("Should refuse a folder that does not exist", func(ctx SpecContext) {
			Expect(svc.Place(ctx, db, at(nil, nil), at(new(uuid.New()), nil))).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	It("Should refuse to move a built-in channel into a project", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{Handle: "control", DataType: telem.JSONT, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Declare(ctx, &ch)
		})).To(Succeed())
		tx := DeferClose(db.OpenTx())
		Expect(svc.NewWriter(tx).Apply(ctx, ch.Key(), set("project", proj.Key))).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`can't move built-in channel "control"`)),
		))
	})
})
