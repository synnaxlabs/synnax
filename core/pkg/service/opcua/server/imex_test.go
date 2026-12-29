// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Imports", func() {
	ItImportsDevices(func(ctx SpecContext) Devices {
		GinkgoHelper()
		e := openEnv(ctx, db)
		tx := DeferClose(db.OpenTx())
		s := server.Server{
			Rack:       e.racks.EmbeddedKey,
			Name:       "Fridge",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return Devices{
			Tx:      tx,
			Service: e.svc,
			Stored:  s.ResourceID(),
			Rack:    e.racks.EmbeddedKey.ResourceID(),
		}
	})
})
