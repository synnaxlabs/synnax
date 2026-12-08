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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DecodeImExEnvelope", func() {
	It("Should decode an envelope exported at v0", func(ctx SpecContext) {
		ic := MustSucceed(versions.DecodeImExEnvelope(
			ctx,
			LoadEnvelope("testdata/import_v0.json"),
		))
		Expect(ic.Name).To(Equal("Engine"))
		Expect(ic.Messages).To(HaveExactElements(SatisfyAll(
			HaveField("Key", uuid.MustParse("00000000-0000-4000-8000-000000000001")),
			HaveField("Name", "Status"),
			HaveField("CycleTime", BeNil()),
		)))
	})
})

var _ = Describe("DecodeV0", func() {
	It("Should keep the enum values of each field of a file that 0.62.0 exported",
		func() {
			ic, ok := MustSucceed2(versions.DecodeV0(
				LoadEnvelope("../testdata/released/v0.62.0/plant_a.json"),
			))
			Expect(ok).To(BeTrue())
			p, ok := ic.Messages[0].Payload.Variant.(v0.JSONPayload)
			Expect(ok).To(BeTrue())
			temp, ok := p.Fields[0].Variant.(v0.FloatJSONField)
			Expect(ok).To(BeTrue())
			Expect(temp.EnumValues).To(HaveLen(4))
			Expect(temp.EnumValues[1]).To(Equal(payload.FloatEntry{
				Label: "HIGH",
				Value: 2.5,
			}))
			mode, ok := p.Fields[1].Variant.(v0.IntegerJSONField)
			Expect(ok).To(BeTrue())
			Expect(mode.EnumValues[3]).To(Equal(payload.IntegerEntry{
				Label: "BIG",
				Value: 1<<53 + 1,
			}))
		},
	)

	DescribeTable("Should keep each message and field at the index that "+
		"DecodeImExEnvelope gives it",
		func(ctx SpecContext, path string) {
			env := LoadEnvelope(path)
			old, ok := MustSucceed2(versions.DecodeV0(env))
			Expect(ok).To(BeTrue())
			current := MustSucceed(versions.DecodeImExEnvelope(ctx, env))
			Expect(old.Messages).To(HaveLen(len(current.Messages)))
			for i, m := range old.Messages {
				Expect(m.Key).To(Equal(current.Messages[i].Key))
			}
		},
		Entry("a 0.62.0 export", "../testdata/released/v0.62.0/plant_a.json"),
		Entry("a binary file", "testdata/import_v0.json"),
	)

	It("Should report a file of v1 or newer as not old", func() {
		ic, ok := MustSucceed2(versions.DecodeV0(imex.Envelope{
			Version: v1.Version,
			Type:    "icd",
		}))
		Expect(ok).To(BeFalse())
		Expect(ic).To(BeZero())
	})

	It("Should fail on a v0 file whose messages it cannot read", func() {
		var env imex.Envelope
		Expect(json.Unmarshal(
			[]byte(`{"version":0,"type":"icd","name":"Engine","messages":"x"}`),
			&env,
		)).To(Succeed())
		Expect(versions.DecodeV0(env)).Error().
			To(MatchError(ContainSubstring("decode envelope body")))
	})
})
