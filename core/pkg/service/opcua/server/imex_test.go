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
	"encoding/json/v2"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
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

	It("Should keep the handle of the stored server", func(ctx SpecContext) {
		e := openEnv(ctx, db)
		tx := DeferClose(db.OpenTx())
		s := server.Server{
			Rack:       e.racks.EmbeddedKey,
			Name:       "Fridge",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(s.Handle).To(Equal("fridge"))
		stored := MustSucceed(e.svc.Export(ctx, tx, s.ResourceID()))
		var file imex.Envelope
		Expect(json.Unmarshal([]byte(fmt.Sprintf(
			`{"version":%d,"type":"opcua_server","name":"Cryostat","handle":"cryostat",
				"connection":{"endpoint":"opc.tcp://boiler:4840"}}`,
			stored.Version,
		)), &file)).To(Succeed())
		env := MustSucceed(file.Keep(stored, nil, nil))
		write := MustSucceed(e.svc.Decode(ctx, env))
		id := s.ResourceID()
		Expect(write(ctx, tx, imex.ImportOptions{Tree: true, Record: &id})).
			To(Equal(id))
		var got server.Server
		Expect(e.svc.NewRetrieve().Where(server.MatchKeys(s.Key)).Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got).To(SatisfyAll(
			HaveField("Name", "Cryostat"), HaveField("Handle", "fridge"),
		))
	})
})
