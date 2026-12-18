// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package node_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Warning", func() {
	warning := node.Warning{Message: "Slow", Description: "Sample faster."}

	It("Should join its message and description in its error text", func() {
		Expect(warning).To(MatchError("Slow: Sample faster."))
	})

	It("Should be found in a wrapped error", func() {
		err := errors.Wrap(warning, "math")
		var w node.Warning
		Expect(errors.As(err, &w)).To(BeTrue())
		Expect(w.Message).To(Equal("Slow"))
	})
})
