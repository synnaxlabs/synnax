// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"encoding/json/v2"
	"fmt"
	"regexp"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/retention/versions"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var acceptance = uuid.MustParse("5b1c3f1e-5f0e-4a55-9f0b-7f6f1d1f9a01")

var _ = Describe("NewFile", func() {
	It("Should write each time as text", func() {
		Expect(versions.NewFile(versions.Rule{
			Key:  uuid.New(),
			Keep: new(90 * telem.Day),
			KeepLonger: []versions.Protection{
				{Label: &acceptance}, {Keep: new(36 * telem.Hour)},
			},
		})).To(Equal(versions.File{
			Keep: "90d",
			KeepLonger: []versions.FileEntry{
				{Label: &acceptance, Keep: "forever"}, {Keep: "1d 12h"},
			},
		}))
	})

	It("Should write a rule that keeps all data", func() {
		Expect(json.Marshal(versions.NewFile(versions.Rule{}))).
			To(MatchJSON(`{"keep":"forever","keep_longer":[]}`))
	})

	DescribeTable("Should write a time that KeepPattern matches and a file reads back",
		func(ctx SpecContext, keep telem.TimeSpan) {
			text := versions.NewFile(versions.Rule{Keep: &keep}).Keep
			Expect(text).To(MatchRegexp(versions.KeepPattern))
			var env imex.Envelope
			Expect(json.Unmarshal(fmt.Appendf(
				nil,
				`{"version":0,"type":"retention_rule","keep":%q,"keep_longer":[]}`,
				text,
			), &env)).To(Succeed())
			Expect(versions.DecodeImExEnvelope(ctx, env)).
				To(HaveField("Keep", HaveValue(Equal(keep))))
		},
		Entry("the shortest", telem.Hour),
		Entry("days", 365*telem.Day),
		Entry("hours", 23*telem.Hour),
		Entry("a day and minutes", telem.Day+5*telem.Minute),
		Entry("every unit", telem.Day+telem.Hour+telem.Minute+telem.Second+
			telem.Millisecond+telem.Microsecond+telem.Nanosecond),
		Entry("the longest", telem.TimeSpanMax),
	)
})

var _ = Describe("KeepPattern", func() {
	pattern := regexp.MustCompile(versions.KeepPattern)
	DescribeTable("Should refuse a text",
		func(text string) { Expect(pattern.MatchString(text)).To(BeFalse()) },
		Entry("with a word for the unit", "30 days"),
		Entry("with a number alone", "30"),
		Entry("shorter than an hour", "59m"),
		Entry("with units in another order", "12h 1d"),
		Entry("with one unit twice", "1d 1d"),
		Entry("with two spaces", "1d  12h"),
		Entry("with no space", "1d12h"),
		Entry("of zero", "0d"),
		Entry("that is negative", "-30d"),
		Entry("with a fraction", "1.5d"),
		Entry("in upper case", "Forever"),
		Entry("that is empty", ""),
	)
})

var _ = Describe("DecodeImExEnvelope", func() {
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil, `{"version":%d,"type":"retention_rule",%s}`, version, fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode a rule with no key and no target", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(0, fmt.Sprintf(
			`"key":%q,"keep":"48h","keep_longer":[{"label":%q,"keep":"forever"},`+
				`{"keep":"180d"}]`,
			uuid.New(), acceptance,
		)))).To(Equal(versions.Rule{
			Keep: new(2 * telem.Day),
			KeepLonger: []versions.Protection{
				{Label: &acceptance}, {Keep: new(180 * telem.Day)},
			},
		}))
	})

	const refusal = `must be "forever" or at least one hour, such as "30d" or "1d 12h"`

	DescribeTable("Should refuse a rule",
		func(ctx SpecContext, version int, fields, message string) {
			Expect(versions.DecodeImExEnvelope(ctx, read(version, fields))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
		},
		Entry("with no time", 0, `"keep_longer":[]`, "keep: required"),
		Entry("with no list", 0, `"keep":"30d"`, "keep_longer: required"),
		Entry("with a time in words", 0, `"keep":"30 days","keep_longer":[]`,
			`keep: must be written as "30d"`),
		Entry("with a time of hours in minutes", 0, `"keep":"90m","keep_longer":[]`,
			`keep: must be written as "1h 30m"`),
		Entry("with a text that is no time", 0, `"keep":"long","keep_longer":[]`,
			"keep: "+refusal),
		Entry("with a time that no span holds", 0,
			`"keep":"999999999999d","keep_longer":[]`, "keep: "),
		Entry("with an entry with no time", 0, `"keep":"30d","keep_longer":[{}]`,
			"keep_longer.0.keep: required"),
		Entry("with an entry shorter than an hour", 0,
			`"keep":"30d","keep_longer":[{"keep":"60d"},{"keep":"5m"}]`,
			"keep_longer.1.keep: "+refusal),
		Entry("of a version that it does not know", 99,
			`"keep":"30d","keep_longer":[]`,
			`"retention_rule" up to version 0, and the file has version 99`),
	)
})
