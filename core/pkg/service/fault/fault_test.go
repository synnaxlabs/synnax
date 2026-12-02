// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reporter", func() {
	var (
		node     testutil.Node
		layer    *service.Layer
		reporter *fault.Reporter
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
		reporter = fault.New(fault.Config{})
		DeferCleanup(StartRun(reporter.Run))
	})
	// descriptions returns the description of each status that r raised.
	descriptions := func(ctx context.Context) []string {
		GinkgoHelper()
		var found []status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().
			Entries(&found).
			Exec(ctx, node.DB)).To(Succeed())
		raised := lo.Filter(found, func(st status.Status[any], _ int) bool {
			return st.Message == "Failed to delete the data of deleted channels"
		})
		return lo.Map(raised, func(st status.Status[any], _ int) string {
			return st.Description
		})
	}

	It("Should hold each error until Bind, then raise an error status for it", func(
		ctx SpecContext,
	) {
		reporter.Handle(errors.New("failed to remove the files"))
		Consistently(descriptions).WithArguments(ctx).Should(BeEmpty())
		reporter.Bind(node.DB, layer.Status)
		Eventually(descriptions).WithArguments(ctx).
			Should(ConsistOf("failed to remove the files"))
	})

	It("Should raise a status for each error after Bind", func(ctx SpecContext) {
		reporter.Bind(node.DB, layer.Status)
		reporter.Handle(errors.New("first"))
		reporter.Handle(errors.New("second"))
		Eventually(descriptions).WithArguments(ctx).Should(ConsistOf("first", "second"))
		var found []status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().
			Entries(&found).
			Exec(ctx, node.DB)).To(Succeed())
		for _, st := range found {
			if st.Description == "first" {
				Expect(st.Variant).To(Equal(status.VariantError))
			}
		}
	})
})
