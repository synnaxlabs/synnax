// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Import of an old line plot", func() {
	// A line of a v5 to v7 file names its channels only in its key, as the text
	// "<y-axis>---<x-axis>---<range>---<x-channel>---<y-channel>".
	It("Should keep the style of a line whose x channel is deleted", func(
		ctx SpecContext,
	) {
		n := testutil.NewUpgradedNode(ctx)
		db := n.DB
		layer := MustOpenContext(svclayer.Open(ctx, n))
		svc := MustSucceed(apiimex.NewService(apiimex.ServiceConfig{
			ImEx:     layer.ImEx,
			Channel:  layer.Channel,
			Resource: layer.Resource,
			Status:   layer.Status,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		proj := project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, layer.Channel, 2))
		x, y := keys[0], keys[1]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, x, false)
		})).To(Succeed())
		u := CreateUser(ctx, db, layer)
		grant := func(action access.Action, objects ...resource.ID) {
			Grant(ctx, db, layer, u, []access.Action{action}, objects...)
		}
		grant(access.ActionCreate, resource.ID{Type: resource.TypeLineplot})
		grant(access.ActionUpdate, project.ResourceID(proj.Key))
		grant(
			access.ActionRetrieve,
			project.ResourceID(proj.Key),
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeColor},
		)

		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(nil, `{
			"version": 6,
			"type": "lineplot",
			"key": "11111111-2222-3333-4444-555555555555",
			"name": "Pressures",
			"title": {"level": "h4", "visible": true},
			"legend": {"hidden": false, "position": {"x": 50, "y": 50}},
			"channels": {
				"x1": %[1]d, "x2": 0, "y1": [%[2]d], "y2": [], "y3": [], "y4": []
			},
			"ranges": {"x1": ["recent"], "x2": []},
			"lines": [{
				"key": "y1---x1---recent---%[1]d---%[2]d",
				"color": "#ff0000",
				"stroke_width": 7.5,
				"downsample": 4,
				"downsample_mode": "average"
			}],
			"rules": []
		}`, x, y), &env)).To(Succeed())
		fctx := AuthedCtx(ctx, u)
		fctx.Set("params", fmt.Sprintf(
			`{"filename":"Pressures.json","parent":"project:%s"}`,
			proj.Key,
		))
		id := MustSucceed(bind.WriteRights(binder, svc.Import)(fctx, env))

		var plot lineplot.LinePlot
		Expect(layer.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(uuid.MustParse(id.Key))).
			Entry(&plot).
			Exec(ctx, db)).To(Succeed())
		Expect(plot.Channels.X1).To(BeNil())
		Expect(plot.Lines).To(HaveLen(1))
		Expect(plot.Lines[0].YChannel).To(Equal(y))
		Expect(plot.Lines[0].StrokeWidth).To(Equal(7.5))
	})
})
