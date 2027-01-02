// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/metrics"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var object = resource.ID{Type: resource.TypeBuiltin, Key: "metrics"}

var _ = Describe("Service", func() {
	It("Should refuse a configuration without metrics", func() {
		Expect(metrics.NewService()).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("RetrieveLoad", func() {
		It("Should return the load to a user that may read the metrics", func(
			ctx SpecContext,
		) {
			reader := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionRetrieve, reader.ResourceID(), object)
			StartRun(svc.Metrics.Run)
			Eventually(svc.Metrics.Load).
				Should(HaveField("Memory", BeNumerically(">", 0)))
			load := MustSucceed(retrieveLoad(
				AuthedCtx(ctx, reader),
				metrics.RetrieveLoadRequest{},
			))
			Expect(load.Memory).To(BeNumerically(">", 0))
			Expect(load.Disk).To(HaveValue(Equal(framer.DiskSpace{
				Size:    10 * telem.Gigabyte,
				Free:    4 * telem.Gigabyte,
				Reserve: 500 * telem.Megabyte,
			})))
			Expect(load.Filling).To(BeNil())
		})

		It("Should refuse a user that may not", func(ctx SpecContext) {
			other := CreateUser(ctx, db, svc)
			Expect(retrieveLoad(
				AuthedCtx(ctx, other),
				metrics.RetrieveLoadRequest{},
			)).Error().To(Denied(other, access.ActionRetrieve, object))
		})
	})
})
