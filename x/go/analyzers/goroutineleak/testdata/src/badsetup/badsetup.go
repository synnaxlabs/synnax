// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package badsetup

func BeforeSuite(...any) bool                    { return true }
func SynchronizedBeforeSuite(...any) bool        { return true }
func BeforeAll(...any) bool                      { return true }
func BeforeEach(...any) bool                     { return true }
func ShouldNotLeakGoroutines(...any)             {}
func ShouldNotLeakGoroutinesPerSpec(...any) bool { return true }
func openFixture()                               {}

var ready = make(chan struct{})

var _ = ShouldNotLeakGoroutinesPerSpec()

// Missing the leak check entirely.
var _ = BeforeSuite(func() { // want "BeforeSuite must call ShouldNotLeakGoroutines"
	openFixture()
})

// Present, but not the first statement.
var _ = BeforeAll(func() { // want "BeforeAll must call ShouldNotLeakGoroutines"
	openFixture()
	ShouldNotLeakGoroutines() // want "must be the first statement of a BeforeSuite"
})

// The function for the other processes opens with something else.
var _ = SynchronizedBeforeSuite(func() []byte { // want "SynchronizedBeforeSuite must call"
	ShouldNotLeakGoroutines()
	return nil
}, func([]byte) {
	openFixture()
})

// An empty body.
var _ = BeforeAll(func() {}) // want "BeforeAll must call ShouldNotLeakGoroutines"

// The first statement is not a call.
var _ = BeforeAll(func() { // want "BeforeAll must call ShouldNotLeakGoroutines"
	var opened bool
	_ = opened
})

// The first statement is an expression that is not a call.
var _ = BeforeAll(func() { // want "BeforeAll must call ShouldNotLeakGoroutines"
	<-ready
})

// A named function is not checked.
var _ = BeforeAll(openFixture)

// Correct: leak check is the first statement — no diagnostic.
var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	openFixture()
})

// BeforeEach is a per-spec node, covered by ShouldNotLeakGoroutinesPerSpec — not flagged.
var _ = BeforeEach(func() {
	openFixture()
})
