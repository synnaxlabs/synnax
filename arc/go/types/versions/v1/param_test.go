// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	msgpacktestutil "github.com/synnaxlabs/x/encoding/msgpack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Param", func() {
	Describe("DecodeMsgpack", func() {
		It("Should decode new lowercase msgpack fields", func() {
			original := types.Param{
				Name: "rate",
				Type: types.Type{Kind: types.KindF64},
			}
			data := MustSucceed(msgpacktestutil.Marshal(original))
			var decoded types.Param
			Expect(msgpack.Unmarshal(data, &decoded)).To(Succeed())
			Expect(decoded.Name).To(Equal("rate"))
			Expect(decoded.Type.Kind).To(Equal(types.KindF64))
		})
		It("Should decode legacy uppercase Go field names", func() {
			legacy := struct {
				Name  string
				Type  types.Type
				Value any
			}{
				Name:  "rate",
				Type:  types.Type{Kind: types.KindF32},
				Value: "100",
			}
			data := MustSucceed(msgpacktestutil.Marshal(legacy))
			var decoded types.Param
			Expect(msgpack.Unmarshal(data, &decoded)).To(Succeed())
			Expect(decoded.Name).To(Equal("rate"))
			Expect(decoded.Type.Kind).To(Equal(types.KindF32))
		})
	})
})
