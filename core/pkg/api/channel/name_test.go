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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Names", func() {
	Describe("A name clash", func() {
		codec := api.NewErrorCodec()
		// wire returns the payload that a client gets for err.
		wire := func(err error) errors.Payload { return codec.Encode(err, false) }

		It("Should reach a client as a validation error on the channel's handle", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			createNamedChannel(ctx, name, telem.Float32T)
			chs := []channel.Channel{
				{Handle: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
				{Handle: name, DataType: telem.Float32T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(WithTransform(wire, Equal(wire(validate.PathedError(
				validate.Errorf(
					"a channel with the handle %s already exists",
					name,
				),
				"1",
				"handle",
			)))))
		})

		It("Should reach a client as a validation error on the folder's handle", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			createChannelGroup(ctx, name)
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(WithTransform(wire, Equal(wire(validate.PathedError(
				validate.Errorf(
					"a group with the handle %s already exists",
					name,
				),
				"handle",
			)))))
		})
	})
})
