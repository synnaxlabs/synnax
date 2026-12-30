// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apitext "github.com/synnaxlabs/synnax/pkg/api/text"
	"github.com/synnaxlabs/synnax/pkg/service/text"
)

var _ = Describe("Pages by name", func() {
	// An older build could store a name that the Core now refuses.
	It("Should page past a stored name that ends with a space", func(
		ctx SpecContext,
	) {
		prefix := "Page " + uuid.New().String()
		unclean := &text.Style{
			Key:    uuid.New(),
			Name:   prefix + " a ",
			Size:   14,
			Weight: 400,
		}
		next := &text.Style{
			Key:    uuid.New(),
			Name:   prefix + " b",
			Size:   14,
			Weight: 400,
		}
		w := gorp.WrapWriter[text.Key, *text.Style](db)
		Expect(w.Set(ctx, unclean, next)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(w.Delete(ctx, unclean.Key, next.Key)).To(Succeed())
		})
		var page apitext.RetrieveResponse
		Expect(post(rootToken, "/api/v1/text/style/retrieve", apitext.RetrieveRequest{
			Order: &apitext.Order{Field: apitext.OrderFieldName},
			After: &apitext.Cursor{Key: unclean.Key, Name: &unclean.Name},
			Limit: new(uint32(1)),
		}, &page)).To(Succeed())
		Expect(page.TextStyles).To(ConsistOf(HaveField("Key", next.Key)))
	})
})
