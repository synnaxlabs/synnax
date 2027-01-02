// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freighter_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
)

var _ = Describe("Authenticated", func() {
	It("Should call the function of a parent context", func(ctx SpecContext) {
		calls := 0
		parent := freighter.WithOnAuthenticated(ctx, func() { calls++ })
		child, cancel := context.WithCancel(parent)
		defer cancel()
		freighter.Authenticated(child)
		Expect(calls).To(Equal(1))
		freighter.Authenticated(parent)
		Expect(calls).To(Equal(2))
	})

	It("Should do nothing on a context with no function", func(ctx SpecContext) {
		Expect(func() { freighter.Authenticated(ctx) }).ToNot(Panic())
	})
})
