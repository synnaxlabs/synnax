// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/orc"
	v0 "github.com/synnaxlabs/x/filter/versions/v0"
)

// point has its own Orc codec, as a generated struct does.
type point struct{ X int32 }

func (p point) EncodeOrc(w *orc.Writer) error {
	w.Int32(p.X)
	return nil
}

func (p *point) DecodeOrc(r *orc.Reader) (err error) {
	p.X, err = r.Int32()
	return err
}

var _ = Describe("Codec of a type argument with its own codec", func() {
	DescribeTable("Should round-trip a set",
		func(original v0.Set[point]) {
			w := orc.NewWriter(0)
			Expect(original.EncodeOrc(w)).To(Succeed())
			var decoded v0.Set[point]
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(decoded.DecodeOrc(r)).To(Succeed())
			Expect(decoded).To(Equal(original))
		},
		Entry("with an eq", v0.Set[point]{Eq: &point{X: 3}}),
		Entry("with no eq", v0.Set[point]{In: []point{{X: 4}}}),
	)
})
