// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds the shared helpers for Ginkgo and Gomega specs: the suite
// configuration, goroutine leak checks, assertions that unwrap results, and deep
// equality.
package testutil

import (
	"context"
	"io"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// MustSucceed is a test helper that asserts the error is nil and returns the value.
// This is useful for unwrapping Go's value-error return pattern in test assertions.
//
// Common use cases include:
//   - Function calls: result := MustSucceed(someFunc())
//   - Method calls: data := MustSucceed(file.Read())
//   - Channel operations: frame := MustSucceed(reader.Next())
//
// If err is non-nil, the test will fail at the call site with proper line number
// reporting.
//
// Example:
//
//	ch := client.CreateChannel("temperature")
//	data := MustSucceed(ch.Read()) // Returns data if err is nil
//	result := MustSucceed(failingFunc()) // Fails the test
func MustSucceed[T any](value T, err error) T {
	return MustSucceedWithOffset[T](1)(value, err)
}

// MustSucceedWithOffset returns a function that asserts the error is nil and returns
// the value, with an additional stack offset for proper error reporting. This is useful
// when wrapping MustSucceed in helper functions.
//
// The offset parameter adjusts the call stack depth for error reporting. Use offset=1
// when wrapping this function directly, offset=2 when wrapping it in a function that
// wraps it, etc.
//
// Example:
//
//	func ReadHelper(ch Channel) Data {
//	    // Use offset=1 so errors point to the caller of ReadHelper
//	    return MustSucceedWithOffset[Data](1)(ch.Read())
//	}
//
//	func DoubleWrappedHelper(ch Channel) Data {
//	    // Use offset=2 since we're two levels deep
//	    return MustSucceedWithOffset[Data](2)(ch.Read())
//	}
func MustSucceedWithOffset[T any](offset int) func(value T, err error) T {
	return func(value T, err error) T {
		gomega.ExpectWithOffset(offset+1, err).ToNot(gomega.HaveOccurred())
		return value
	}
}

// MustSucceed2 is a test helper that asserts the error is nil and returns two values.
// This is useful for unwrapping functions that return two values and an error in test
// assertions.
//
// Example:
//
//	key, name := MustSucceed2(parseKeyAndName(input))
func MustSucceed2[A, B any](a A, b B, err error) (A, B) {
	gomega.ExpectWithOffset(1, err).ToNot(gomega.HaveOccurred())
	return a, b
}

// MustCommit is a test helper that commits the writer, asserts that the commit succeeds
// with control authority, and returns the end of the commit.
func MustCommit[T any](w interface{ Commit() (T, bool, error) }) T {
	ginkgo.GinkgoHelper()
	end, authorized := MustSucceed2(w.Commit())
	gomega.Expect(authorized).To(gomega.BeTrue())
	return end
}

// MustBeOk is a test helper that asserts the ok value is true and returns the value.
// This is useful for unwrapping Go's comma-ok idiom in test assertions.
//
// Common use cases include:
//   - Map lookups: value := MustBeOk(myMap["key"])
//   - Type assertions: str := MustBeOk(myInterface.(string))
//   - Channel receives: msg := MustBeOk(<-myChan)
//
// If ok is false, the test will fail at the call site with proper line number
// reporting.
//
// Example:
//
//	m := map[string]int{"foo": 42}
//	val := MustBeOk(m["foo"]) // Returns 42
//	val := MustBeOk(m["bar"]) // Fails the test
func MustBeOk[T any](value T, ok bool) T {
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue())
	return value
}

// MustOpen is a test helper that asserts the error is nil, registers a cleanup that
// closes the value at the end of the current Ginkgo scope, and returns the value.
// It collapses the common pattern of unwrapping an Open/New call and scheduling its
// Close teardown into a single expression.
//
// Example:
//
//	table := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, entry]{DB: db}))
func MustOpen[T io.Closer](v T, err error) T {
	ginkgo.GinkgoHelper()
	gomega.Expect(err).ToNot(gomega.HaveOccurred())
	DeferClose(v)
	return v
}

// MustOpenContext is MustOpen for a value whose Close takes a ctx. The cleanup closes
// the value under its own ctx.
func MustOpenContext[T interface {
	Close(ctx context.Context) error
}](v T, err error) T {
	gomega.ExpectWithOffset(1, err).ToNot(gomega.HaveOccurred())
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(v.Close(ctx)).To(gomega.Succeed())
	})
	return v
}

// DeferCloseContext is DeferClose for a value whose Close takes a ctx. The cleanup
// closes the value under its own ctx.
func DeferCloseContext[T interface {
	Close(ctx context.Context) error
}](v T) T {
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		gomega.Expect(v.Close(ctx)).To(gomega.Succeed())
	})
	return v
}

func DeferClose[T io.Closer](v T) T {
	ginkgo.DeferCleanup(func() { gomega.Expect(v.Close()).To(gomega.Succeed()) })
	return v
}
