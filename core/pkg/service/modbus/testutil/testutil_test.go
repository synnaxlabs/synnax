// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NewServer", func() {
	It("Should return a server that the server writer stores", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		s := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		key := s.Key
		Expect(key).ToNot(BeZero())
		Expect(modbustestutil.NewServer(layer.Rack.EmbeddedKey).Key).ToNot(Equal(key))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		Expect(s.Key).To(Equal(key))
		Expect(layer.Modbus.Servers.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Exists(ctx, node.DB)).To(BeTrue())
	})
})

var _ = Describe("NewReadTask", func() {
	It("Should return a task that the task writer stores", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		ch := channel.Channel{
			Handle:     "coil",
			DataType: telem.Uint8T,
			Virtual:  true,
		}
		s := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		var t task.Task
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &s); err != nil {
				return err
			}
			t = modbustestutil.NewReadTask(s.Key, ch.Key())
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		Expect(t.Type).To(Equal("modbus_read"))
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchKeys(t.Key)).
			Exists(ctx, node.DB)).To(BeTrue())
	})
})
