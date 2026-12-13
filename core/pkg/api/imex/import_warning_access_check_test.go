// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"crypto/rand"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apistatus "github.com/synnaxlabs/synnax/pkg/api/status"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the warning of an older Arc file import", Ordered, func() {
	var (
		layer    *service.Layer
		db       *gorp.DB
		retrieve freighter.UnaryHandler[
			apistatus.RetrieveRequest,
			apistatus.RetrieveResponse,
		]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n := testutil.NewNode(ctx)
		db = n.DB
		layer = MustOpenContext(svclayer.Open(ctx, n))
		statuses := MustSucceed(apistatus.NewService(apistatus.ServiceConfig{
			Status: layer.Status,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		retrieve = bind.Read(binder, statuses.Retrieve)
	})

	It("Should name no folder that a user who can retrieve every status cannot "+
		"retrieve", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		hidden := MustSucceed(layer.Group.CreateOrRetrieve(
			ctx,
			"hidden_"+rand.Text(),
			resource.TypeChannel,
		))
		chs := []channel.Channel{
			{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			},
			{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       &hidden.Key,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Channel.NewWriter(tx)
			for i := range chs {
				if err := w.Create(ctx, &chs[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		arcName := "warn_" + rand.Text()
		file := MustSucceed(json.Marshal(map[string]any{
			"version": 4,
			"type":    "arc",
			"name":    arcName,
			"source": map[string]any{
				"mode": "text",
				"text": map[string]any{"raw": "func f() f32 { return " + name + " }"},
			},
		}))
		var env imex.Envelope
		Expect(json.Unmarshal(file, &env)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.ImEx.Import(ctx, tx, env, imex.ImportOptions{})
			return err
		})).To(Succeed())
		reader := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			user.User{Name: uuid.New().String()},
		))
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			reader.Key,
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeStatus},
		))
		res := MustSucceed(
			retrieve(AuthedCtx(ctx, reader), apistatus.RetrieveRequest{}),
		)
		for _, s := range res.Statuses {
			Expect(s.Message + s.Description).ToNot(ContainSubstring(hidden.Name))
		}
	})
})
