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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete order", Ordered, func() {
	var (
		node  testutil.Node
		chSvc *channel.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		chSvc = openService(ctx, node)
		node.Framer.SetChannelResolver(chSvc.ChannelResolver())
	})

	It("Should fail as not found a writer open that waits out the committed delete "+
		"of its stored channel", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		tx := node.DB.OpenTx()
		Expect(chSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
		opened := make(chan error, 1)
		go func() {
			w, err := node.Framer.OpenWriter(
				context.WithoutCancel(ctx),
				framer.WriterConfig{
					ControlSubject: control.Subject{Key: "waiting", Name: "waiting"},
					Keys:           channel.Keys{ch.Key()},
					Start:          telem.Now(),
				},
			)
			if err == nil {
				err = w.Close()
			}
			opened <- err
		}()
		Consistently(opened).ShouldNot(Receive())
		Expect(tx.Commit(ctx)).To(Succeed())
		Expect(tx.Close()).To(Succeed())
		var err error
		Eventually(opened).Should(Receive(&err))
		Expect(err).To(SatisfyAll(
			MatchError(cesium.ErrChannelNotFound),
			MatchError(ContainSubstring(fmt.Sprintf("%d", ch.Key()))),
		))
	})
})
