// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package value_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/value"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Value", func() {
	var flags *pflag.FlagSet
	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		flags = pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.Bool("bool", false, "")
		flags.Int("int", 0, "")
		flags.Int64("int64", 0, "")
		flags.Uint16("uint16", 0, "")
		flags.String("string", "", "")
		flags.StringSlice("list", nil, "")
	})

	DescribeTable("Check should accept a value that viper converts",
		func(name string, v any) {
			viper.Set(name, v)
			Expect(value.Check(flags.Lookup(name))).To(Succeed())
		},
		Entry("no value", "bool", nil),
		Entry("empty text", "int", ""),
		Entry("a boolean", "bool", true),
		Entry("a boolean as text", "bool", "true"),
		Entry("a number as text", "int64", "12"),
		Entry("a port as text", "uint16", "65535"),
		Entry("a text as a number", "string", 12),
		Entry("a list", "list", []any{"a", "b"}),
	)

	DescribeTable("Check should reject a value of another type",
		func(name string, v any, message string) {
			viper.Set(name, v)
			Expect(value.Check(flags.Lookup(name))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(message)),
			))
		},
		Entry("a boolean", "bool", "yes",
			`invalid --bool: "yes" is not true or false`),
		Entry("a number", "int", "big", `invalid --int: "big" is not a number`),
		Entry("a large number", "int64", []any{1},
			"invalid --int64: the value is not a number"),
		Entry("a port", "uint16", "http",
			`invalid --uint16: "http" is not a number from 0 to 65535`),
		Entry("a text", "string", []any{"a"},
			"invalid --string: the value is not text"),
		Entry("a list", "list", map[string]any{"a": 1},
			"invalid --list: the value is not a list of text"),
	)

	It("Check should panic for a flag of an unknown type", func() {
		flags.Float64("ratio", 0, "")
		Expect(func() {
			Expect(value.Check(flags.Lookup("ratio"))).To(Succeed())
		}).To(PanicWith("unknown type float64 of --ratio"))
	})

	Describe("CheckAll", func() {
		It("Should accept flags with no value", func() {
			Expect(value.CheckAll(flags)).To(Succeed())
		})

		It("Should return the error of the first flag that has one", func() {
			viper.Set("bool", "yes")
			viper.Set("int", "big")
			Expect(value.CheckAll(flags)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("--bool")),
			))
		})
	})
})
