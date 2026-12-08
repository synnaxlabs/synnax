// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package idempotency_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Key", func() {
	DescribeTable("Should parse a quoted key",
		func(name, raw, expected string) {
			k, ok, err := idempotency.Key(freighter.Params{name: raw})
			Expect(err).ToNot(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(k).To(Equal(expected))
		},
		Entry("plain", "Idempotency-Key", `"abc"`, "abc"),
		Entry("gRPC lowercase", "idempotency-key", `"abc"`, "abc"),
		Entry("escaped quote", "Idempotency-Key", `"a\"b"`, `a"b`),
		Entry("escaped backslash", "Idempotency-Key", `"a\\b"`, `a\b`),
		Entry("surrounding space", "Idempotency-Key", ` "abc" `, "abc"),
	)

	DescribeTable("Should reject an invalid key",
		func(raw string) {
			_, ok, err := idempotency.Key(freighter.Params{idempotency.Header: raw})
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(validate.ErrValidation))
		},
		Entry("unquoted", "abc"),
		Entry("empty", `""`),
		Entry("bare quote inside", `"a"b"`),
		Entry("bad escape", `"a\nb"`),
		Entry("trailing backslash", `"a\"`),
		Entry("control character", "\"a\tb\""),
		Entry("too long", `"`+strings.Repeat("a", 256)+`"`),
	)

	It("Should report no key when params carry none", func() {
		k, ok, err := idempotency.Key(freighter.Params{})
		Expect(err).ToNot(HaveOccurred())
		Expect(ok).To(BeFalse())
		Expect(k).To(BeEmpty())
		Expect(idempotency.Has(freighter.Params{})).To(BeFalse())
	})
})

var _ = Describe("ErrorProvider", func() {
	DescribeTable("Should round-trip each error",
		func(err error) {
			codec := errors.NewCodec(idempotency.ErrorProvider())
			Expect(codec.Decode(codec.Encode(err, false))).To(MatchError(err))
		},
		Entry("in progress", idempotency.ErrInProgress),
		Entry("mismatch", idempotency.ErrMismatch),
	)
})
