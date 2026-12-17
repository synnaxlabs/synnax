// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package udp_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/udp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		svc *udp.Service
		ic  icd.ICD
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(udp.OpenService(ctx, udp.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
			ICD:     icdSvc,
			Status:  statusSvc,
		}))
		ic = icd.ICD{Name: "Pump"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
	})

	It("Should store the configs of UDP read and write tasks", func() {
		Expect(svc.Read.Type()).To(Equal("udp_read"))
		Expect(svc.Write.Type()).To(Equal("udp_write"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write))
	})

	It("Should reference the ICD of each read entry and write target", func() {
		Expect(db.References("icd")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_read_config", Name: "entries.icd",
			}),
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_write_config", Name: "targets.icd",
			}),
		))
	})

	It("Should reference the socket of each read and write task", func() {
		Expect(db.References("udp_socket")).To(ContainElements(
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_read_config", Name: "device",
			}),
			HaveField("ID", gorp.ReferenceID{
				Table: "udp_write_config", Name: "device",
			}),
		))
	})

	It("Should check each entry of a read task config against its ICD", func(
		ctx SpecContext,
	) {
		gone := uuid.New()
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
			"entries": []any{map[string]any{
				"icd":      ic.Key,
				"messages": []any{map[string]any{"message": gone}},
			}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError("entries.0.messages.0.message: the ICD Pump does not have "+
				"the message"),
		))
	})

	It("Should check each target of a write task config against its ICD", func(
		ctx SpecContext,
	) {
		gone := uuid.New()
		Expect(svc.Write.Prepare(ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
			"targets": []any{map[string]any{
				"icd":     ic.Key,
				"message": map[string]any{"message": gone},
			}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				"targets.0.message.message: the ICD Pump does not have the message",
			),
		))
	})
})
