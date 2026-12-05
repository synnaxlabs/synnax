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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
)

var _ = Describe("Services", func() {
	It("Should create a rack with each key", func(ctx SpecContext) {
		r := testutil.OpenServices(ctx)
		keys := []rack.Key{rack.NewKey(1, 2), rack.NewKey(1, 3)}
		r.CreateRacks(ctx, keys...)
		var racks []rack.Rack
		Expect(r.Rack.NewRetrieve().
			Where(rack.MatchKeys(keys...)).
			Entries(&racks).
			Exec(ctx, r.DB)).To(Succeed())
		Expect(racks).To(ConsistOf(
			HaveField("Key", keys[0]),
			HaveField("Key", keys[1]),
		))
	})
})
