// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package layer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Layer", func() {
	Describe("Open", func() {
		It("should open a covered layer", func(ctx SpecContext) {
			node := disttestutil.NewNode(ctx)
			l := MustOpenContext(layer.Open(ctx, node))
			Expect(l.License.Retrieve().State).To(Equal(license.StateOk))
		})
	})

	Describe("Start", func() {
		It("should return once the Driver has started its stored tasks", func(
			ctx SpecContext,
		) {
			node := disttestutil.NewNode(ctx)
			l := layer.Start(ctx, node)
			var scan task.Task
			Expect(l.Task.NewRetrieve().
				Where(task.MatchTypes(sift.ScanTaskType)).
				Entry(&scan).
				Exec(ctx, node.DB)).To(Succeed())
			var stat task.Status
			Expect(l.Status.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](
					task.ResourceID(scan.Key),
				)).
				Entry(&stat).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stat.Details.Running).To(BeTrue())
		})
	})

	Describe("FollowGit", func() {
		It("should let the layer fetch from the host", func(ctx SpecContext) {
			node := disttestutil.NewNode(ctx)
			l := MustOpenContext(layer.Open(ctx, node))
			repository := testutil.NewRepository()
			head := repository.Commit(map[string]string{"config/synnax.json": "{}"})
			layer.FollowGit(ctx, node.DB, l, repository.ServeHTTPS(nil), "config")
			Expect(l.GitRemote.Fetch(ctx)).To(SatisfyAll(
				HaveField("Theirs", head),
				HaveField("Remote.Branch", "main"),
				HaveField("Remote.Folder", "config"),
			))
		})
	})
})
