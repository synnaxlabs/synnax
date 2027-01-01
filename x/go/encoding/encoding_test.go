// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package encoding_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
)

var errBase = errors.New("base failure")

var _ = DescribeTable("TrimBOM",
	func(text, expected string) {
		Expect(encoding.TrimBOM([]byte(text))).To(BeEquivalentTo(expected))
	},
	Entry("Should keep text with no mark", "text", "text"),
	Entry("Should keep empty text", "", ""),
	Entry("Should drop a mark", "\ufefftext", "text"),
	Entry("Should drop two marks", "\ufeff\ufefftext", "text"),
	Entry("Should keep a mark after the start", "a\ufeffb", "a\ufeffb"),
	Entry("Should keep part of a mark", "\xef\xbbtext", "\xef\xbbtext"),
	Entry("Should keep the mark of UTF-16", "\xff\xfet\x00", "\xff\xfet\x00"),
)

var _ = DescribeTable("RemoveBOMs",
	func(text, expected string) {
		Expect(encoding.RemoveBOMs([]byte(text))).To(BeEquivalentTo(expected))
	},
	Entry("Should keep text with no mark", "text", "text"),
	Entry("Should drop a mark at the start", "\ufefftext", "text"),
	Entry("Should drop a mark in the middle", "a\n\ufeffb", "a\nb"),
	Entry("Should keep part of a mark", "a\xef\xbbb", "a\xef\xbbb"),
)

var _ = Describe("SugarDecodingError", func() {
	It("Should return nil for a nil base error", func() {
		Expect(encoding.SugarDecodingError(new(int), nil)).To(Succeed())
	})

	It("Should mark the error as a decode failure", func() {
		Expect(encoding.SugarDecodingError(new(int), errBase)).To(
			MatchError(ContainSubstring("failed to decode")),
		)
	})

	It("Should keep the base error in the error chain", func() {
		Expect(encoding.SugarDecodingError(new(int), errBase)).To(
			MatchError(errBase),
		)
	})

	It("Should retain the base error in the verbose format", func() {
		err := encoding.SugarDecodingError(new(int), errBase)
		Expect(fmt.Sprintf("%+v", err)).To(ContainSubstring("base failure"))
	})

	It("Should name the type that the value points to", func() {
		Expect(encoding.SugarDecodingError(new(int), errBase)).To(
			MatchError("failed to decode int: base failure"),
		)
	})
})

var _ = Describe("SugarEncodingError", func() {
	It("Should return nil for a nil base error", func() {
		Expect(encoding.SugarEncodingError(1, nil)).To(Succeed())
	})

	It("Should mark the error as an encode failure", func() {
		Expect(encoding.SugarEncodingError(make(chan int), errBase)).To(
			MatchError(ContainSubstring("failed to encode")),
		)
	})

	It("Should retain the base error in the verbose format", func() {
		err := encoding.SugarEncodingError(make(chan int), errBase)
		Expect(fmt.Sprintf("%+v", err)).To(ContainSubstring("base failure"))
	})

	It("Should keep the base error as its cause", func() {
		Expect(encoding.SugarEncodingError(make(chan int), errBase)).To(
			MatchError(errBase),
		)
	})

	It("Should include the base error in its message", func() {
		Expect(encoding.SugarEncodingError(make(chan int), errBase)).To(
			MatchError(ContainSubstring("base failure")),
		)
	})

	It("Should name the type of the value", func() {
		Expect(encoding.SugarEncodingError(make(chan int), errBase)).To(
			MatchError("failed to encode chan int: base failure"),
		)
	})

	It("Should name the type that the value points to", func() {
		Expect(encoding.SugarEncodingError(new(int), errBase)).To(
			MatchError("failed to encode int: base failure"),
		)
	})

	It("Should describe a nil value without panicking", func() {
		Expect(encoding.SugarEncodingError(nil, errBase)).To(
			MatchError("failed to encode <nil>: base failure"),
		)
	})
})
