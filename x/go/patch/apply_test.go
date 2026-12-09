// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Apply", func() {
	It("Should return the document with the action applied", func() {
		doc := span{Start: 1, End: 2}
		Expect(patch.Apply(doc, patch.Set{Path: []string{"end"}, Value: 5})).
			To(Equal(span{Start: 1, End: 5}))
		Expect(doc).To(Equal(span{Start: 1, End: 2}))
	})
	It("Should return the error of an action that does not begin", func() {
		Expect(patch.Apply(span{Start: 1}, patch.Set{})).Error().
			To(MatchError(validate.ErrValidation))
	})
	It("Should return the error of the Patch method", func() {
		Expect(patch.Apply(span{Start: 1}, patch.Set{Path: []string{"middle"}})).
			Error().To(MatchError(validate.ErrValidation))
	})
})
