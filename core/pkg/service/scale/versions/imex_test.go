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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale/versions"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("NewFile", func() {
	It("Should write each date as a day and leave out one that is absent", func() {
		s := versions.Scale{
			Name: "PT-104", Calibrated: new(telem.TimeStamp(20760 * telem.Day)),
		}
		Expect(versions.NewFile(s)).
			To(Equal(versions.File{Scale: s, Calibrated: "2026-11-03"}))
	})
})

var _ = Describe("DecodeImExEnvelope", func() {
	const line = `"curve":{"type":"linear","slope":125}`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil, `{"version":%d,"type":"scale","name":"PT-104",%s}`, version, fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode a file with the name of the envelope and no key", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(
			0,
			`"key":"`+uuid.New().String()+`","input_unit":"V","due":"2026-11-03",`+line,
		)))
		Expect(got).To(Equal(versions.Scale{
			Name:      "PT-104",
			InputUnit: "V",
			Curve:     curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
			Due:       new(telem.TimeStamp(20760 * telem.Day)),
		}))
	})

	DescribeTable("Should refuse a date",
		func(ctx SpecContext, field, value string) {
			Expect(versions.DecodeImExEnvelope(
				ctx, read(0, `"`+field+`":`+value+`,`+line),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					field+": must be a day, such as 2026-11-03: validation error",
				),
			))
		},
		Entry("with a time of day", "calibrated", `"2026-11-03T05:00:00Z"`),
		Entry("that is a number", "due", `1793664000000000000`),
		Entry("that no month has", "due", `"2026-02-30"`),
		Entry("with one digit for the day", "calibrated", `"2026-11-3"`),
		Entry("that no time stamp holds", "due", `"2300-01-01"`),
		Entry("that is empty", "due", `""`),
	)

	It("Should refuse a version that it does not know", func(ctx SpecContext) {
		// A newer version can write a date in another form.
		env := read(99, `"due":"3 Nov 2026",`+line)
		Expect(versions.DecodeImExEnvelope(ctx, env)).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("scale version 99")),
			))
	})

	It("Should refuse a file with no curve", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(0, `"input_unit":"V"`))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`file is not a scale: no "curve" field`)),
			))
	})
})
