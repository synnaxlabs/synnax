// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil stands in for the package that declares the leak checks.
package testutil

func Describe(...any) bool                       { return true }
func It(...any) bool                             { return true }
func ShouldNotLeakGoroutines(...any)             {}
func ShouldNotLeakGoroutinesPerSpec(...any) bool { return true }

var _ = Describe("Leak", func() {
	ShouldNotLeakGoroutinesPerSpec()
	It("checks its own body", func() { ShouldNotLeakGoroutines() })
})
