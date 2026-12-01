// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	msgpacktestutil "github.com/synnaxlabs/x/encoding/msgpack/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/vmihailenco/msgpack/v5"
)

type record struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

var _ = Describe("Testutil", func() {
	Describe("Marshal", func() {
		It("Should name each struct field by its json tag", func() {
			b := MustSucceed(msgpacktestutil.Marshal(record{Name: "valve", Count: 2}))
			var m map[string]any
			Expect(msgpack.Unmarshal(b, &m)).To(Succeed())
			Expect(m).To(HaveKeyWithValue("name", "valve"))
			Expect(m).To(HaveKey("count"))
		})
	})

	Describe("Codec", func() {
		It("Should write the same bytes from Encode and EncodeStream", func() {
			v := record{Name: "valve", Count: 2}
			var buf bytes.Buffer
			Expect(msgpacktestutil.Codec.EncodeStream(&buf, v)).To(Succeed())
			Expect(msgpacktestutil.Codec.Encode(v)).To(Equal(buf.Bytes()))
		})

		It("Should decode what it encodes", func() {
			b := MustSucceed(
				msgpacktestutil.Codec.Encode(record{Name: "valve", Count: 2}),
			)
			var out record
			Expect(msgpacktestutil.Codec.Decode(b, &out)).To(Succeed())
			Expect(out).To(Equal(record{Name: "valve", Count: 2}))
		})

		It("Should decode a stream", func() {
			b := MustSucceed(
				msgpacktestutil.Codec.Encode(record{Name: "pump", Count: 3}),
			)
			var out record
			Expect(msgpacktestutil.Codec.DecodeStream(bytes.NewReader(b), &out)).
				To(Succeed())
			Expect(out).To(Equal(record{Name: "pump", Count: 3}))
		})

		It("Should name the type of a value it cannot encode", func() {
			Expect(msgpacktestutil.Codec.Encode(make(chan int))).Error().
				To(MatchError(ContainSubstring("type=chan int")))
		})
	})
})
