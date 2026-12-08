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
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NewServer", func() {
	It("Should return a server that the server writer stores", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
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
