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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = DescribeTable("Should refuse a create with no data type", func(
	ctx SpecContext,
	ch channel.Channel,
) {
	ch.Name = UniqueChannelName()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, &ch)
	})).To(SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("data_type")),
	))
	Expect(svc.NewRetrieve().
		Where(channel.MatchNames(ch.Name)).
		Exists(ctx, db)).To(BeFalse())
},
	Entry("Of a stored channel", channel.Channel{}),
	Entry("Of a virtual channel", channel.Channel{Virtual: true}),
	Entry("Of a free channel", channel.Channel{RawKey: channel.FreeKey, Virtual: true}),
)
