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
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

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
			0, `"key":"`+uuid.New().String()+`","input_unit":"V",`+line,
		)))
		Expect(got).To(Equal(versions.Scale{
			Name:      "PT-104",
			InputUnit: "V",
			Curve:     curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
		}))
	})

	It("Should refuse a version that it does not know", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, line))).Error().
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
