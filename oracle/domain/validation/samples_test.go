// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/x/testutil"
)

func ident(name string) resolution.ExpressionValue {
	return resolution.ExpressionValue{Kind: resolution.ValueKindIdent, IdentValue: name}
}

func integer(v int64) resolution.ExpressionValue {
	return resolution.ExpressionValue{Kind: resolution.ValueKindInt, IntValue: v}
}

func domainsOf(values ...resolution.ExpressionValue) map[string]resolution.Domain {
	return map[string]resolution.Domain{
		"validate": {
			Name: "validate",
			Expressions: resolution.Expressions{{
				Name:   validation.MaxSamplesPerReadRule,
				Values: values,
			}},
		},
	}
}

var _ = Describe("SamplesPerRead", func() {
	Describe("ParseSamplesPerRead", func() {
		It("Should return nil when the domains set no rule", func() {
			Expect(MustSucceed(validation.ParseSamplesPerRead(nil))).To(BeNil())
		})

		It("Should parse a rule that counts every item", func() {
			Expect(MustSucceed(validation.ParseSamplesPerRead(domainsOf(
				integer(1000),
				ident("sample_rate"),
				ident("stream_rate"),
				ident("channels"),
			)))).To(Equal(&validation.SamplesPerRead{
				Max:        1000,
				SampleRate: "sample_rate",
				StreamRate: "stream_rate",
				Items:      "channels",
			}))
		})

		It("Should parse a rule that counts the items with a flag", func() {
			Expect(MustSucceed(validation.ParseSamplesPerRead(domainsOf(
				integer(1000),
				ident("sample_rate"),
				ident("stream_rate"),
				ident("channels"),
				ident("if"),
				ident("enabled"),
			)))).To(Equal(&validation.SamplesPerRead{
				Max:        1000,
				SampleRate: "sample_rate",
				StreamRate: "stream_rate",
				Items:      "channels",
				Flag:       "enabled",
				Counted:    true,
			}))
		})

		It("Should parse a rule that counts the items without a flag", func() {
			rule := MustSucceed(validation.ParseSamplesPerRead(domainsOf(
				integer(1000),
				ident("sample_rate"),
				ident("stream_rate"),
				ident("channels"),
				ident("unless"),
				ident("disabled"),
			)))
			Expect(rule.Flag).To(Equal("disabled"))
			Expect(rule.Counted).To(BeFalse())
		})

		DescribeTable("Should reject a malformed rule",
			func(errMsg string, values ...resolution.ExpressionValue) {
				Expect(validation.ParseSamplesPerRead(domainsOf(values...))).
					Error().To(MatchError(ContainSubstring(errMsg)))
			},
			Entry("with too few values", "must be max_samples_per_read",
				integer(1000), ident("sample_rate"), ident("stream_rate")),
			Entry("with five values", "must be max_samples_per_read",
				integer(1000), ident("sample_rate"), ident("stream_rate"),
				ident("channels"), ident("if")),
			Entry("with a max of zero", "its max must be a positive integer",
				integer(0), ident("sample_rate"), ident("stream_rate"),
				ident("channels")),
			Entry("with a max that is not an integer",
				"its max must be a positive integer",
				ident("max"), ident("sample_rate"), ident("stream_rate"),
				ident("channels")),
			Entry("with a field that is not an identifier",
				"must be max_samples_per_read",
				integer(1000), integer(1), ident("stream_rate"), ident("channels")),
			Entry("with a word other than if or unless",
				"must be max_samples_per_read",
				integer(1000), ident("sample_rate"), ident("stream_rate"),
				ident("channels"), ident("when"), ident("enabled")),
		)
	})

	Describe("SamplesPerReadOf", func() {
		It("Should return the rule of a type", func() {
			t := resolution.Type{Domains: domainsOf(
				integer(10),
				ident("sample_rate"),
				ident("stream_rate"),
				ident("channels"),
			)}
			Expect(validation.SamplesPerReadOf(t).Max).To(Equal(int64(10)))
		})

		It("Should return nil for a malformed rule", func() {
			t := resolution.Type{Domains: domainsOf(integer(10))}
			Expect(validation.SamplesPerReadOf(t)).To(BeNil())
		})
	})

	Describe("Message", func() {
		It("Should name the stream rate and the items in words", func() {
			rule := validation.SamplesPerRead{
				Max:        1000,
				StreamRate: "stream_rate",
				Items:      "channels",
			}
			Expect(rule.Message()).To(Equal(
				"must be at most 1,000 times the stream rate, divided by the number " +
					"of channels, or by 1 when there are none",
			))
		})

		It("Should name only the items that an if flag counts", func() {
			rule := validation.SamplesPerRead{
				Max:        100_000_000,
				StreamRate: "stream_rate",
				Items:      "channels",
				Flag:       "enabled",
				Counted:    true,
			}
			Expect(rule.Message()).To(Equal(
				"must be at most 100,000,000 times the stream rate, divided by the " +
					"number of enabled channels, or by 1 when there are none",
			))
		})

		It("Should name only the items that an unless flag counts", func() {
			rule := validation.SamplesPerRead{
				Max:        100,
				StreamRate: "stream_rate",
				Items:      "channels",
				Flag:       "disabled",
			}
			Expect(rule.Message()).To(Equal(
				"must be at most 100 times the stream rate, divided by the number of " +
					"channels that are not disabled, or by 1 when there are none",
			))
		})
	})
})
