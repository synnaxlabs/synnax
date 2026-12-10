// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// importPlanOf returns a handler that answers as h does, with the plan of the import
// that the response of h carries.
func importPlanOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		imported, ok := res.Variant.(apiimpact.ImportResponse)
		Expect(ok).To(BeTrue())
		return imported.Plan, nil
	}
}

var _ = Describe("Imports", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
			RBAC:    layer.RBAC,
			Impact:  layer.Impact,
			Tree:    layer.Tree,
			Channel: layer.Channel,
			ImEx:    layer.ImEx,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		plan = importPlanOf(bind.Read(binder, svc.Plan))
		apply = importPlanOf(svc.ApplyHandler(binder))
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createChannel := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	deleteChannel := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	// createImporter returns a user that may import a log into proj and retrieve proj
	// and each of readable.
	createImporter := func(ctx SpecContext, readable ...channel.Key) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			user.User{Name: uuid.New().String()},
		))
		grant := func(action access.Action, objects ...resource.ID) {
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				u.Key,
				[]access.Action{action},
				objects...,
			))
		}
		grant(access.ActionCreate, resource.ID{Type: resource.TypeLog})
		grant(access.ActionUpdate, project.ResourceID(proj.Key))
		grant(
			access.ActionRetrieve,
			append(
				channel.ResourceIDsFromKeys(readable),
				project.ResourceID(proj.Key),
			)...,
		)
		return u
	}
	// importOf returns the import into proj of a log file whose entries hold keys.
	importOf := func(keys ...channel.Key) apiimpact.ImportChange {
		entries := make([]string, len(keys))
		for i, k := range keys {
			entries[i] = fmt.Sprintf(`{"channel":%d}`, k)
		}
		return apiimpact.ImportChange{
			File: `{"version":2,"type":"log","name":"Pressures","channels":[` +
				strings.Join(entries, ",") + "]}",
			Filename: "Pressures.json",
			Parent:   new(project.ResourceID(proj.Key)),
		}
	}
	logChannels := func(ctx SpecContext, id resource.ID) []channel.Key {
		GinkgoHelper()
		var l log.Log
		Expect(layer.Log.NewRetrieve().
			Where(log.MatchKeys(uuid.MustParse(id.Key))).
			Entry(&l).
			Exec(ctx, db)).To(Succeed())
		keys := make([]channel.Key, len(l.Channels))
		for i, e := range l.Channels {
			keys[i] = e.Channel
		}
		return keys
	}

	It("Should plan an import, then write the file with the picks of its plan", func(
		ctx SpecContext,
	) {
		kept := createChannel(ctx)
		dropped := createChannel(ctx)
		lost := createChannel(ctx)
		deleteChannel(ctx, lost.Key())
		u := createImporter(ctx, kept.Key(), dropped.Key(), lost.Key())
		change := apiimpact.Change{
			Variant: importOf(kept.Key(), dropped.Key(), lost.Key()),
		}
		picks := map[string]impact.Effect{
			dropped.ResourceID().String(): impact.EffectDrop,
		}
		p := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change, Picks: picks},
		))
		Expect(p.Entries).To(ConsistOf(
			impact.Entry{
				Record:  kept.ResourceID(),
				Effect:  impact.EffectKeep,
				Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
				Default: new(impact.EffectKeep),
				Path:    new(kept.Name),
			},
			impact.Entry{
				Record:  dropped.ResourceID(),
				Effect:  impact.EffectDrop,
				Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
				Default: new(impact.EffectKeep),
				Path:    new(dropped.Name),
			},
			impact.Entry{Record: lost.ResourceID(), Effect: impact.EffectDrop},
		))
		Expect(p.Records).To(BeEmpty())
		applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  p.Token,
			Picks:  picks,
		}))
		Expect(applied.Entries).To(Equal(p.Entries))
		Expect(applied.Records).To(HaveLen(1))
		Expect(applied.Records[0].Type).To(Equal(resource.TypeLog))
		Expect(
			logChannels(ctx, applied.Records[0]),
		).To(Equal([]channel.Key{kept.Key()}))
	})

	It("Should refuse an apply with the token of a plan that changed", func(
		ctx SpecContext,
	) {
		kept, lost := createChannel(ctx), createChannel(ctx)
		u := createImporter(ctx, kept.Key(), lost.Key())
		change := apiimpact.Change{Variant: importOf(kept.Key(), lost.Key())}
		p := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: change}))
		deleteChannel(ctx, lost.Key())
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  p.Token,
		})).Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
	})

	DescribeTable(
		"Should refuse to plan a file that links a key that the subject cannot "+
			"retrieve, and name no record, whether or not a channel holds it",
		func(ctx SpecContext, keyOf func(SpecContext) channel.Key) {
			k := keyOf(ctx)
			u := createImporter(ctx)
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: apiimpact.Change{Variant: importOf(k)},
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(channel.ResourceID(k).String()))),
			))
		},
		Entry("a live channel", func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			return createChannel(ctx).Key()
		}),
		Entry("a deleted channel", func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			lost := createChannel(ctx)
			deleteChannel(ctx, lost.Key())
			return lost.Key()
		}),
		Entry("a key that this Core never issued", func(SpecContext) channel.Key {
			return 4_000_000
		}),
	)

	DescribeTable(
		"Should refuse an import into a parent or a group that the subject cannot "+
			"retrieve, before any plan",
		func(
			ctx SpecContext,
			name func(SpecContext, *apiimpact.ImportChange) resource.ID,
		) {
			u := createImporter(ctx)
			c := importOf()
			named := name(ctx, &c)
			change := apiimpact.Change{Variant: c}
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: change})).
				Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(named.String())),
			))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{Change: change})).
				Error().To(MatchError(access.ErrDenied))
		},
		Entry(
			"a parent",
			func(ctx SpecContext, c *apiimpact.ImportChange) resource.ID {
				GinkgoHelper()
				other := project.Project{Name: "Other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Project.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				c.Parent = new(project.ResourceID(other.Key))
				return *c.Parent
			},
		),
		Entry(
			"a group",
			func(ctx SpecContext, c *apiimpact.ImportChange) resource.ID {
				GinkgoHelper()
				g := group.Group{Name: "Logs", Scope: resource.TypeLog}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Group.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				c.Group = &g.Key
				return g.ResourceID()
			},
		),
	)

	DescribeTable(
		"Should refuse an import with bad options",
		func(ctx SpecContext, edit func(*apiimpact.ImportChange), field string) {
			u := createImporter(ctx)
			c := importOf()
			edit(&c)
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: apiimpact.Change{Variant: c},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry(
			"no filename",
			func(c *apiimpact.ImportChange) { c.Filename = "" },
			"filename",
		),
		Entry(
			"a parent with no key",
			func(c *apiimpact.ImportChange) {
				c.Parent = new(resource.ID{Type: resource.TypeProject})
			},
			"parent",
		),
		Entry(
			"a file that is not JSON",
			func(c *apiimpact.ImportChange) { c.File = "{" },
			"file",
		),
	)
})
