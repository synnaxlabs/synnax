// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	"github.com/synnaxlabs/x/testutil"
)

// DescribeWhere adds the specs that the filter that match builds from each case of the
// vectors in file matches the records of the case, and that match rejects an invalid
// line. field is the JSON name of a string field of W, and rackOf returns the rack
// that a record sits on. open opens the service of the records on env and returns its
// retrieve. DescribeWhere then creates the racks and the records of the vectors.
func DescribeWhere[
	K gorp.Key,
	R gorp.Entry[K],
	W, F any,
	Q vectors.Retrieve[Q, F, R],
	PR interface {
		*R
		gorp.Entry[K]
	},
](
	file string,
	match func(W) (F, error),
	field string,
	rackOf func(R) rack.Key,
	open func(ctx context.Context, env *Services) func() Q,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("Where", ginkgo.Ordered, func() {
		var (
			db       *gorp.DB
			retrieve func() Q
		)
		v := testutil.MustSucceed(vectors.Read[R, W](file))
		ginkgo.BeforeAll(func(ctx ginkgo.SpecContext) {
			testutil.ShouldNotLeakGoroutines()
			env := OpenServices(ctx)
			db = env.DB
			retrieve = open(ctx, env)
			env.CreateRacks(ctx, vectors.Distinct(v, rackOf)...)
			vectors.Create[K, R, W, PR](ctx, db, v)
		})
		vectors.DescribeCases(
			v,
			match,
			func() Q { return retrieve() },
			func() gorp.Snapshot { return db },
		)
		vectors.ItRejectsInvalidLines(match, field)
	})
}
