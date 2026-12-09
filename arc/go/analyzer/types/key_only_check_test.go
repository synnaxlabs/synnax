// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Key-only channel check", func() {
	t := types.Variable("T", nil)
	u := types.Variable("U", nil)
	v := types.Variable("V", nil)
	channel := types.Param{Name: "channel", Type: types.WriteChan(t)}
	DescribeTable(
		"Should use a channel only by key unless another parameter uses its own type "+
			"variable",
		func(props types.FunctionProperties, keyOnly bool) {
			props.Inputs = append(types.Params{channel}, props.Inputs...)
			Expect(atypes.KeyOnly(types.Function(props), "channel")).To(Equal(keyOnly))
		},
		Entry("another type variable as an input",
			types.FunctionProperties{Inputs: types.Params{{Name: "v", Type: u}}},
			true,
		),
		Entry("a series of another type variable as an output",
			types.FunctionProperties{
				Outputs: types.Params{{Name: "v", Type: types.Series(u)}},
			},
			true,
		),
		Entry("a function that takes another type variable",
			types.FunctionProperties{Inputs: types.Params{{
				Name: "f",
				Type: types.Function(types.FunctionProperties{
					Inputs: types.Params{{Name: "v", Type: u}},
				}),
			}}},
			true,
		),
		Entry("another type variable constrained by a third",
			types.FunctionProperties{
				Inputs: types.Params{{Name: "v", Type: types.Variable("U", &v)}},
			},
			true,
		),
		Entry("another type variable constrained by the channel's",
			types.FunctionProperties{
				Inputs: types.Params{{Name: "v", Type: types.Variable("U", &t)}},
			},
			false,
		),
	)
})
