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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const fields = `,"data_type":"float32","virtual":true,"description":"Helium"`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"channel","name":"pt_1","key":1048577%s}`,
			version,
			fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode an export with no key and the name of the file", func(
		ctx SpecContext,
	) {
		Expect(versions.DecodeImExEnvelope(ctx, read(3, fields))).
			To(Equal(versions.Channel{
				Name:        "pt_1",
				DataType:    telem.Float32T,
				Virtual:     true,
				Description: "Helium",
			}))
	})

	It("Should decode the text of a unit as the one of a new channel", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(3, fields+
			`,"unit":"psi","units":{"4":"bar"}`)))
		Expect(got.Unit).To(BeZero())
		Expect(got.Units).To(Equal(map[versions.UnitKey]string{0: "psi"}))
	})

	It("Should drop the place that a file names", func(ctx SpecContext) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(3, fields+
			`,"group":"11111111-2222-3333-4444-555555555555"`+
			`,"project":"11111111-2222-3333-4444-555555555556"`)))
		Expect(got.Group).To(BeNil())
		Expect(got.Project).To(BeNil())
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, fields))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("and the file has version 99")),
			))
	})

	It("Should refuse a file with no data type", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(3, ""))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("data_type")),
		))
	})
})
