// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package folder_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("KeyFromResourceID", func() {
	It("Should return the key that ResourceID holds", func() {
		key := uuid.New()
		Expect(folder.KeyFromResourceID(folder.ResourceID(key))).To(Equal(key))
	})
	DescribeTable("Should refuse",
		func(id resource.ID, message string) {
			Expect(folder.KeyFromResourceID(id)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("an ID of another type",
			resource.ID{Type: resource.TypeGroup, Key: uuid.New().String()},
			`must be an Arc folder, got "group"`),
		Entry("a key that is no UUID",
			resource.ID{Type: resource.TypeArcFolder, Key: "feed"},
			`invalid Arc folder key "feed"`),
	)
})
