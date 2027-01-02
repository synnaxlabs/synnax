// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gob_test

import (
	"bytes"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/gob"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type toEncode struct {
	Value int
}

var _ = Describe("Codec", func() {
	It("Should encode and decode", func() {
		b := MustSucceed(gob.Codec.Encode(toEncode{1}))
		var d toEncode
		Expect(gob.Codec.Decode(b, &d)).To(Succeed())
		Expect(d).To(Equal(toEncode{1}))
		var d2 toEncode
		Expect(gob.Codec.DecodeStream(bytes.NewReader(b), &d2)).To(Succeed())
		Expect(d2).To(Equal(toEncode{1}))
	})
	It("Should add error info on encoding failure", func() {
		Expect(gob.Codec.Encode(make(chan int))).Error().
			To(MatchError(ContainSubstring("failed to encode chan int")))
	})
	It("Should return an error when encoding a nil value", func() {
		Expect(gob.Codec.Encode(nil)).Error().
			To(MatchError(ContainSubstring("failed to encode <nil>")))
	})

	It("Should keep the value out of encoding errors", func() {
		type credentials struct {
			Password string
			Any      any
		}
		value := credentials{Password: "fake-secret", Any: struct{ X int }{1}}
		noSecret := SatisfyAll(
			MatchError(ContainSubstring("failed to encode gob_test.credentials")),
			WithTransform(
				func(err error) string { return fmt.Sprintf("%+v", err) },
				Not(ContainSubstring("fake-secret")),
			),
		)
		Expect(gob.Codec.Encode(value)).Error().To(noSecret)
		Expect(gob.Codec.Encode(&value)).Error().To(noSecret)
		Expect(gob.Codec.EncodeStream(&bytes.Buffer{}, value)).To(noSecret)
	})
	It("Should include a stack trace on encoding errors", func() {
		_, err := gob.Codec.Encode(make(chan int))
		Expect(err).To(MatchError(ContainSubstring("failed to encode chan int")))
		stack := errors.GetStackTrace(err)
		Expect(stack.String()).ToNot(BeEmpty())
		Expect(stack.String()).To(ContainSubstring(".go"))
	})
	It("Should include a stack trace on decoding errors", func() {
		err := gob.Codec.Decode([]byte("invalid"), &toEncode{})
		Expect(err).To(MatchError(ContainSubstring("failed to decode")))
		stack := errors.GetStackTrace(err)
		Expect(stack.String()).ToNot(BeEmpty())
		Expect(stack.String()).To(ContainSubstring(".go"))
	})
})
