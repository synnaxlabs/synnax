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
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Reduce", func() {
	parent := uuid.New()
	base := folder.Folder{Key: uuid.New(), Name: "lib", Parent: &parent}

	It("Should reject a create", func() {
		Expect(folder.Reduce(
			base,
			folder.NewCreateAction(folder.CreatePayload{Folder: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("only the Core dispatches a folder create")),
		))
	})

	It("Should set the name and keep the key and the parent", func() {
		res := MustSucceed(folder.Reduce(base, folder.NewSetAction(
			folder.SetPayload{Path: []string{"name"}, Value: "valves"},
		)))
		Expect(res).To(Equal(
			folder.Folder{Key: base.Key, Name: "valves", Parent: &parent},
		))
	})

	It("Should reject a change of the key", func() {
		Expect(folder.Reduce(base, folder.NewSetAction(
			folder.SetPayload{Path: []string{"key"}, Value: uuid.New().String()},
		))).Error().To(MatchError(validate.ErrValidation))
	})
})
