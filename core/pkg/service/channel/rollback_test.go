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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Create rollback", func() {
	var (
		node testutil.Node
		svc  *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node)
	})
	newIndex := func() channel.Channel {
		return channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
	}

	It("Should free the name of a create whose commit fails", func(ctx SpecContext) {
		ch := newIndex()
		rollback := errors.New("rollback")
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			gorp.BeforeCommit(tx, func(context.Context) error { return rollback })
			return nil
		})).To(MatchError(rollback))
		again := newIndex()
		again.Name = ch.Name
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &again)
		})).To(Succeed())
	})
})
