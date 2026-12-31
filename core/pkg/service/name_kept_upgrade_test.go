// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Kept name upgrade", func() {
	createIfExists := func(
		ctx SpecContext,
		n testutil.Node,
		svc *channel.Service,
		name string,
	) (channel.Channel, error) {
		ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		err := n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch, channel.RetrieveIfExists())
		})
		return ch, err
	}

	It("Should retrieve the channel of a v0.62 name when a create gives that name",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{"Tank (psi)"},
				func([]channelv1.Channel) {},
			)
			l := MustOpenContext(layer.Open(ctx, n))
			ch := MustSucceed(createIfExists(ctx, n, l.Channel, "Tank (psi)"))
			Expect(ch.Key()).To(Equal(stored[0].Key()))
			Expect(ch.Handle).To(Equal("tank_psi"))
			Expect(ch.Name).To(Equal("Tank (psi)"))
		})

	It(
		"Should retrieve the channel that v0.62 retrieved for a name kept in two folders",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			rigs := folder("Rigs")
			stored := storeV062(
				ctx,
				n,
				[]string{"pt", "pt"},
				func(cs []channelv1.Channel) {
					cs[0].Group = &rigs.Key
				},
				rigs,
			)
			// A v0.62 create that retrieves by name took the last match in key order,
			// which is also the channel that Arc binds the name to.
			bound := stored[1].Key()
			Expect(bound).To(BeNumerically(">", stored[0].Key()))
			l := MustOpenContext(layer.Open(ctx, n))
			// The upgrade renames no name that its channels hold in two folders.
			names := handlesOf(ctx, n, stored)
			Expect(names[stored[0].Key()]).To(Equal("pt"))
			Expect(names[bound]).To(Equal("pt"))
			sym := MustSucceed(resolver.New(l.Channel, n.DB, nil).Resolve(ctx, "pt"))
			Expect(channel.Key(sym.ID)).To(Equal(bound))
			ch := MustSucceed(createIfExists(ctx, n, l.Channel, "pt"))
			Expect(ch.Key()).To(Equal(bound))
		},
	)
})
