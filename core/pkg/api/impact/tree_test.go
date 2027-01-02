// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ExportTree", func() {
	const source = "func double(x f64) f64 { return x * 2 }\n"
	var (
		layer  *service.Layer
		db     *gorp.DB
		export func(
			ctx SpecContext,
			u user.User,
			req apiimpact.TreeExportRequest,
		) (apiimex.ExportedFiles, error)
		proj    project.Project
		events  log.Log
		program arc.Arc
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder := openRoutes(db, layer)
		read := bind.Read(binder, svc.ExportTree)
		export = func(
			ctx SpecContext,
			u user.User,
			req apiimpact.TreeExportRequest,
		) (apiimex.ExportedFiles, error) {
			return read(AuthedCtx(ctx, u), req)
		}
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			events = defaults.Fill(log.Log{Name: "Events", Project: &proj.Key})
			if err := layer.Log.NewWriter(tx).Create(ctx, &events); err != nil {
				return err
			}
			program = arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "interlock",
				Project: &proj.Key,
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: source},
				}},
			}}}
			return layer.Arc.NewWriter(tx).Create(ctx, &program)
		})).To(Succeed())
	})
	// reader makes a user who can read objects and, as each built-in role can, the text
	// styles.
	reader := func(ctx SpecContext, objects ...resource.ID) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx, db, layer.RBAC, layer.User, user.User{Name: uuid.New().String()},
		))
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			append(objects, resource.ID{Type: resource.TypeTextStyle})...,
		))
		return u
	}

	It("Should write each record as indented JSON, and an Arc beside its text", func(
		ctx SpecContext,
	) {
		u := reader(
			ctx, proj.ResourceID(), events.ResourceID(), program.ResourceID(),
		)
		res := MustSucceed(export(ctx, u, apiimpact.TreeExportRequest{
			Projects: []project.Key{proj.Key},
		}))
		files := res.Files
		Expect(files).To(HaveLen(5))
		Expect(files["projects/stand/arc/interlock.arc"]).To(Equal(source))
		Expect(files["projects/stand/logs/events.json"]).To(SatisfyAll(
			HavePrefix("{\n  \"version\": "),
			HaveSuffix("\n}\n"),
			ContainSubstring("\n  \"type\": \"log\",\n"),
			ContainSubstring(`"name": "Events"`),
			Not(ContainSubstring(events.Key.String())),
		))
		Expect(files).To(SatisfyAll(
			HaveKey("synnax.json"),
			HaveKey("projects/stand/project.json"),
			HaveKey("projects/stand/arc/interlock.json"),
		))
		Expect(res.Unnamed).To(BeEmpty())
	})

	It("Should list each left-out link with a name that the subject can read", func(
		ctx SpecContext,
	) {
		fills := make([]ranger.Range, 2)
		view := panel.Panel{Name: "Operations", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			tabs := make([]panel.Tab, len(fills))
			for i := range fills {
				fills[i] = ranger.Range{
					Name:      fmt.Sprintf("Fill %d", i+1),
					TimeRange: telem.NewRangeSeconds(1, 2),
				}
				err := layer.Ranger.NewWriter(tx).Create(ctx, &fills[i])
				if err != nil {
					return err
				}
				tabs[i] = panel.Tab{Variant: panel.ResourceTab{
					Key: uuid.New(), Resource: fills[i].ResourceID(),
				}}
			}
			view.Root = panel.Node{Variant: panel.LeafNode{Tabs: tabs}}
			return layer.Panel.NewWriter(tx).Create(ctx, &view)
		})).To(Succeed())
		u := reader(
			ctx,
			proj.ResourceID(),
			events.ResourceID(),
			program.ResourceID(),
			panel.ResourceID(view.Key),
			fills[0].ResourceID(),
		)
		const at = "projects/stand/panels/operations.json"
		res := MustSucceed(export(ctx, u, apiimpact.TreeExportRequest{
			Projects: []project.Key{proj.Key},
		}))
		Expect(res.Files).To(HaveKey(at))
		Expect(res.Unnamed).To(ConsistOf(
			apiimex.UnnamedLink{
				Path:   at,
				Record: panel.ResourceID(view.Key),
				Field:  "root.tabs.0.resource",
				Target: fills[0].ResourceID(),
				Name:   new("Fill 1"),
			},
			apiimex.UnnamedLink{
				Path:   at,
				Record: panel.ResourceID(view.Key),
				Field:  "root.tabs.1.resource",
				Target: fills[1].ResourceID(),
			},
		))
	},
	)

	It("Should refuse a tree with a record that the subject cannot read", func(
		ctx SpecContext,
	) {
		u := reader(ctx, proj.ResourceID(), program.ResourceID())
		req := apiimpact.TreeExportRequest{Projects: []project.Key{proj.Key}}
		Expect(export(ctx, u, req)).Error().To(MatchError(access.ErrDenied))
		Expect(export(ctx, u, apiimpact.TreeExportRequest{})).
			Error().To(MatchError(access.ErrDenied))
	})

	It("Should refuse a calculation that reads a channel the subject cannot read", func(
		ctx SpecContext,
	) {
		// No file of the project shows a global channel, only the expression names it.
		hidden := channel.Channel{
			Name: "site_pressure", DataType: telem.Float32T, Virtual: true,
		}
		out := channel.Channel{
			Name:     "doubled",
			DataType: telem.Float32T,
			Virtual:  true,
			Project:  &proj.Key,
		}
		calc := calculation.Calculation{Expression: "return site_pressure * 2"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &hidden); err != nil {
				return err
			}
			if err := w.Create(ctx, &out); err != nil {
				return err
			}
			calc.Output = out.Key()
			return layer.Calculation.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
		req := apiimpact.TreeExportRequest{Projects: []project.Key{proj.Key}}
		shown := []resource.ID{
			proj.ResourceID(), events.ResourceID(), program.ResourceID(),
			channel.ResourceID(out.Key()), calculation.ResourceID(calc.Key),
		}
		Expect(export(ctx, reader(ctx, shown...), req)).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"projects/stand/channels/channels.json needs a record that user:",
			)),
			Not(MatchError(ContainSubstring(hidden.Key().String()))),
			Not(MatchError(ContainSubstring(hidden.Name))),
		))
		all := append(slices.Clone(shown), channel.ResourceID(hidden.Key()))
		Expect(MustSucceed(export(ctx, reader(ctx, all...), req)).Files).
			To(HaveKey("projects/stand/channels/channels.json"))
	})

	Describe("A link to a channel", func() {
		const at = "projects/stand/logs/feed/pressures.json"
		var (
			site      channel.Channel
			feed      group.Group
			pressures log.Log
			req       apiimpact.TreeExportRequest
		)
		BeforeEach(func(ctx SpecContext) {
			site = channel.Channel{
				Name: "site_pressure", DataType: telem.Float32T, Virtual: true,
			}
			feed = group.Group{Name: "Feed", Parent: new(proj.ResourceID())}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).Create(ctx, &site); err != nil {
					return err
				}
				if err := layer.Group.NewWriter(tx).Create(ctx, &feed); err != nil {
					return err
				}
				pressures = defaults.Fill(log.Log{
					Name:     "Pressures",
					Project:  &proj.Key,
					Group:    &feed.Key,
					Channels: []log.ChannelEntry{{Channel: site.Key()}},
				})
				return layer.Log.NewWriter(tx).Create(ctx, &pressures)
			})).To(Succeed())
			req = apiimpact.TreeExportRequest{Projects: []project.Key{proj.Key}}
		})
		without := func(ctx SpecContext, hidden ...resource.ID) user.User {
			GinkgoHelper()
			shown := []resource.ID{
				proj.ResourceID(),
				events.ResourceID(),
				program.ResourceID(),
				pressures.ResourceID(),
				feed.ResourceID(),
				channel.ResourceID(site.Key()),
			}
			return reader(ctx, lo.Without(shown, hidden...)...)
		}

		It("Should hold the path of the channel", func(ctx SpecContext) {
			res := MustSucceed(export(ctx, without(ctx), req))
			Expect(res.Files[at]).To(ContainSubstring(`"channel": "site_pressure"`))
		})

		It("Should refuse a channel that the subject cannot read, by the file", func(
			ctx SpecContext,
		) {
			u := without(ctx, channel.ResourceID(site.Key()))
			Expect(export(ctx, u, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(at+" needs a record that user:")),
				Not(MatchError(ContainSubstring(site.Key().String()))),
				Not(MatchError(ContainSubstring(site.Name))),
			))
		})

		It("Should not name a file that the subject cannot read", func(
			ctx SpecContext,
		) {
			u := without(ctx, pressures.ResourceID(), channel.ResourceID(site.Key()))
			Expect(export(ctx, u, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(pressures.Key.String())),
				Not(MatchError(ContainSubstring("pressures"))),
			))
		})

		It("Should refuse a folder that the subject cannot read", func(
			ctx SpecContext,
		) {
			u := without(ctx, feed.ResourceID())
			Expect(export(ctx, u, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(feed.Key.String())),
			))
		})
	})

	It("Should refuse a project that the subject cannot read", func(ctx SpecContext) {
		u := reader(ctx, events.ResourceID(), program.ResourceID())
		Expect(export(ctx, u, apiimpact.TreeExportRequest{
			Projects: []project.Key{proj.Key},
		})).Error().To(MatchError(access.ErrDenied))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		u := reader(ctx, resource.ID{Type: resource.TypeProject})
		Expect(export(ctx, u, apiimpact.TreeExportRequest{
			Projects: []project.Key{uuid.New()},
		})).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("TreeSchema", func() {
	It("Should return the text of the schema that the session package makes", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		svc, _ := openRoutes(node.DB, layer)
		res := MustSucceed(svc.TreeSchema(ctx, struct{}{}))
		Expect(res.Text).To(SatisfyAll(
			HavePrefix("{\n  \"$schema\": "), HaveSuffix("\n}\n"),
		))
		want := MustSucceed(json.Marshal(MustSucceed(session.Schema(layer.ImEx))))
		Expect(res.Text).To(MatchJSON(want))
	})
})
