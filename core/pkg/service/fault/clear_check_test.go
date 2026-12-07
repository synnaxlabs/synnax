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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reporter at a start with no fault", func() {
	// The first pass deletes the status of a failed removal, which marks that the pass
	// ran, in the same transaction that decides the status of key.
	DescribeTable("Should delete each status of a fault that storage reports again "+
		"while it lasts, and keep each other status of an earlier start",
		func(ctx SpecContext, key string, kept bool) {
			node := testutil.NewNode(ctx)
			layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
			reporter := fault.New(fault.Config{})
			DeferCleanup(StartRun(reporter.Run))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Status.NewWriter(tx)
				for _, k := range []string{"storage_fault/remove", key} {
					if err := w.Set(ctx, &status.Status[any]{
						Key:     k,
						Variant: status.VariantError,
						Message: "From an earlier start",
						Time:    telem.Now(),
					}); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			raised := func(k string) error {
				var st status.Status[any]
				return layer.Status.NewRetrieve[any]().
					Where(status.MatchKeys[any](k)).
					Entry(&st).
					Exec(ctx, node.DB)
			}
			reporter.Bind(node.DB, layer.Status)
			Eventually(raised).WithArguments("storage_fault/remove").
				Should(MatchError(query.ErrNotFound))
			if kept {
				Expect(raised(key)).To(Succeed())
			} else {
				Expect(raised(key)).To(MatchError(query.ErrNotFound))
			}
		},
		Entry("damaged deletes", "storage_fault/deletes", false),
		Entry("a skipped channel", "storage_fault/metadata/7", false),
		Entry("torn domains", "storage_fault/torn/9", true),
		Entry("another fault", "storage_fault/other", true),
		Entry("a kind that a later version adds", "storage_fault/later", true),
		Entry("a status that is no storage fault", "channel_kept_data", true),
	)
})
