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
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Layer", func() {
	Describe("Signer", func() {
		It("should sign a license its anchors verify", func() {
			signer := testutil.NewSigner()
			lic := testutil.NewLicense()
			Expect(license.Verify(signer.Anchors, signer.Sign(lic))).To(Equal(lic))
		})
		It("should not verify a license from another signer", func() {
			signer := testutil.NewSigner()
			Expect(license.Verify(
				testutil.NewSigner().Anchors, signer.Sign(testutil.NewLicense()),
			)).Error().To(MatchError(license.ErrInvalid))
		})
	})

	Describe("OpenLayer", func() {
		It("should open a covered layer", func(ctx SpecContext) {
			node := disttestutil.NewNode(ctx)
			layer := MustOpenContext(testutil.OpenLayer(ctx, node))
			Expect(layer.License.Retrieve().State).To(Equal(license.StateOk))
		})
	})

	Describe("StartLayer", func() {
		It("should return once the Driver has started its stored tasks", func(
			ctx SpecContext,
		) {
			node := disttestutil.NewNode(ctx)
			layer := testutil.StartLayer(ctx, node)
			var scan task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchTypes(sift.ScanTaskType)).
				Entry(&scan).
				Exec(ctx, node.DB)).To(Succeed())
			var stat task.Status
			Expect(layer.Status.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](
					task.ResourceID(scan.Key),
				)).
				Entry(&stat).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stat.Details.Running).To(BeTrue())
		})
	})
})
