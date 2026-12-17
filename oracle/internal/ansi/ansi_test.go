// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ansi_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/internal/ansi"
)

var _ = Describe("Style", func() {
	Describe("Render", func() {
		It("Should wrap text in a color and a reset", func() {
			Expect(ansi.Green.Render("ok")).To(Equal("\x1b[38;2;57;255;20mok\x1b[0m"))
		})
	})
	Describe("Bold", func() {
		It("Should add bold to a color", func() {
			Expect(ansi.Red.Bold().Render("no")).
				To(Equal("\x1b[1;38;2;255;71;87mno\x1b[0m"))
		})
	})
})
