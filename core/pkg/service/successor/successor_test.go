// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package successor_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/successor"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Successor", func() {
	var db *gorp.DB
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })

	Describe("Set", func() {
		It("Should record the typed resource that replaces a device", func(
			ctx SpecContext,
		) {
			id := resource.ID{Type: resource.TypeNIDevice, Key: "f4b1"}
			Expect(successor.Set(ctx, db, "01BB4F2A", id)).To(Succeed())
			Expect(successor.Retrieve(db, "01BB4F2A")).To(Equal(id))
		})
	})

	Describe("Retrieve", func() {
		It("Should return not found for a device with no successor", func() {
			Expect(successor.Retrieve(db, "01BB4F2A")).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
