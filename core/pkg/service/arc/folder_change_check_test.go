// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/uri"
)

var _ = Describe("Check: an open Arc document under a folder change", func() {
	folder := func(ctx SpecContext, name string) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, name string, g group.Key) {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g,
		}
		channeltestutil.Create(ctx, db, channelSvc, &ch)
	}
	open := func(ctx SpecContext, path string) *MockClient {
		GinkgoHelper()
		server := MustSucceed(svc.NewLSP(lspConfig))
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		client := &MockClient{}
		server.SetClient(client)
		StartRun(server.Run)
		OpenArcDocument(
			server,
			ctx,
			uri.URI("file:///"+path+".arc"),
			"func test() {\n\tx := "+path+"\n}",
		)
		return client
	}
	doesNotExist := func(path string) OmegaMatcher {
		return ConsistOf(WithTransform(
			DiagnosticMessage,
			ContainSubstring(path+" does not exist"),
		))
	}

	It("Should republish diagnostics when a folder on a path moves", func(
		ctx SpecContext,
	) {
		rig := folder(ctx, "lsp_mv_rig")
		stand := folder(ctx, "lsp_mv_stand")
		create(ctx, "lsp_mv_pt", stand.Key)
		client := open(ctx, "lsp_mv_stand.lsp_mv_pt")
		Expect(client.Diagnostics()).To(BeEmpty())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).
				SetParent(ctx, new(rig.ResourceID()), stand.Key)
		})).To(Succeed())
		Eventually(client.Diagnostics).Should(doesNotExist("lsp_mv_stand.lsp_mv_pt"))
	})

	It("Should clear a diagnostic when a folder rename makes its path name a channel",
		func(ctx SpecContext) {
			stand := folder(ctx, "lsp_heal_stand")
			create(ctx, "lsp_heal_pt", stand.Key)
			client := open(ctx, "lsp_heal_plant.lsp_heal_pt")
			Eventually(client.Diagnostics).
				Should(doesNotExist("lsp_heal_plant.lsp_heal_pt"))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).
					ChangeHandle(ctx, stand.Key, "lsp_heal_plant")
			})).To(Succeed())
			Eventually(client.Diagnostics).Should(BeEmpty())
		})
})
