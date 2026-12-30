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
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/validate"
)

// ItRenamesIfTaken adds the specs that a create of a taken name fails, and that the
// record gets a free name when the request sets rename_if_taken. create sends the
// request for a record called name as a user who can create it, and returns the name in
// the response.
func ItRenamesIfTaken(
	create func(ctx context.Context, name string, renameIfTaken bool) (string, error),
) {
	ginkgo.GinkgoHelper()
	ginkgo.It("Should refuse a taken name unless the request asks for a free one", func(
		ctx ginkgo.SpecContext,
	) {
		name := "Overview " + uuid.New().String()
		gomega.Expect(create(ctx, name, false)).To(gomega.Equal(name))
		gomega.Expect(create(ctx, name, false)).Error().
			To(gomega.MatchError(validate.ErrValidation))
		gomega.Expect(create(ctx, name, true)).To(gomega.Equal(name + " (1)"))
	})
}
