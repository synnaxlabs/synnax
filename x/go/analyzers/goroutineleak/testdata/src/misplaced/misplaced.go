// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package misplaced

func RunSpecs(...any) bool                       { return true }
func Describe(...any) bool                       { return true }
func BeforeEach(...any) bool                     { return true }
func It(...any) bool                             { return true }
func ShouldNotLeakGoroutines(...any)             {}
func ShouldNotLeakGoroutinesPerSpec(...any) bool { return true }
func openFixture()                               {}

var _ = ShouldNotLeakGoroutinesPerSpec()

func TestMisplaced() { RunSpecs() }

var _ = Describe("Misplaced", func() {
	ShouldNotLeakGoroutinesPerSpec() // want "must be registered at package scope"

	BeforeEach(func() {
		openFixture()
		ShouldNotLeakGoroutines() // want "must be the first statement"
	})

	It("checks its own body", func() {
		ShouldNotLeakGoroutines() // want "already covers the body of each spec"
		openFixture()
	})
})
