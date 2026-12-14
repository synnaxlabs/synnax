// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/pb"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Translator", func() {
	Describe("ChannelFromPB", func() {
		It("Should decode the leaseholder", func() {
			msg := MustSucceed(pb.ChannelToPB(channel.Channel{Leaseholder: 3}))
			ch := MustSucceed(pb.ChannelFromPB(msg))
			Expect(ch.Leaseholder).To(Equal(node.Key(3)))
		})

		It("Should refuse a leaseholder that overflows a node key", func() {
			msg := MustSucceed(pb.ChannelToPB(channel.Channel{Leaseholder: 3}))
			msg.Leaseholder = 65537
			Expect(pb.ChannelFromPB(msg)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("NodeKeySetFromPB", func() {
		It("Should refuse an equal key that overflows a node key", func() {
			eq := uint32(65537)
			Expect(pb.NodeKeySetFromPB(&pb.NodeKeySet{Eq: &eq})).Error().
				To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a listed key that overflows a node key", func() {
			Expect(pb.NodeKeySetFromPB(&pb.NodeKeySet{
				In: &pb.NodeKeyList{Values: []uint32{1, 65537}},
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})
})
