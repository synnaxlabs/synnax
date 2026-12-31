// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a status that a client sends with a create", func() {
	// createWithStatus creates, as a subject, a calculation that carries a status the
	// client wrote, and returns the response and the create action of the commit.
	createWithStatus := func(ctx SpecContext) (
		apicalculation.CreateResponse,
		actions.Scoped[calculation.Key, calculation.Action],
	) {
		GinkgoHelper()
		u := createUser(ctx)
		grant(ctx, access.AllActions, u.ResourceID(), anyCalculation, anyChannel)
		read := createVirtual(ctx)
		readFramer(ctx, u, read)
		rec := &Recorder[calculation.Key, calculation.Action]{}
		DeferCleanup(svc.Calculation.Actions().OnChange(rec.Record))
		dispatchKey := uuid.New().String()
		res := MustSucceed(create(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{{
				Calculation: calculation.Calculation{
					Expression: "return " + read.Handle,
					Status: &calculation.Status{
						Variant: status.VariantSuccess,
						Message: "Written by the client",
					},
				},
				Name: "status_" + uuid.New().String()[:8],
			}},
			DispatchKey: dispatchKey,
		}))
		var created actions.Scoped[calculation.Key, calculation.Action]
		Eventually(func(g Gomega) {
			for _, s := range rec.Snapshot() {
				if s.DispatchKey == dispatchKey {
					created = s
				}
			}
			g.Expect(created.Actions).ToNot(BeEmpty())
		}).Should(Succeed())
		return res, created
	}

	It("Should not return the status that the client sent", func(ctx SpecContext) {
		res, _ := createWithStatus(ctx)
		Expect(res.Calculations).To(HaveLen(1))
		Expect(res.Calculations[0].Status).To(BeNil())
	})

	It("Should not broadcast the status that the client sent", func(ctx SpecContext) {
		_, created := createWithStatus(ctx)
		Expect(created.Actions[0].Create).ToNot(BeNil())
		Expect(created.Actions[0].Create.Calculation.Status).To(BeNil())
	})
})
