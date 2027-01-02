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
	"github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const fields = `,"entries":[{"key":"open","value":1,"name":"Open"}]`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"enumeration","name":"Main","key":%q%s}`,
			version,
			"11111111-2222-3333-4444-555555555555",
			fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode an export with no key and the name of the file", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(1, fields)))
		Expect(got.Key).To(Equal(uuid.Nil()))
		Expect(got.Name).To(Equal("Main"))
		Expect(got.Entries).To(HaveExactElements(HaveField("Key", "open")))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, fields))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("and the file has version 99")),
			))
	})

	It("Should refuse a file with no entries field", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(1, ""))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring("entries")),
		))
	})
})

var _ = Describe("DecodeBody", func() {
	body := func() msgpack.EncodedJSON {
		return msgpack.EncodedJSON{
			"key":  "11111111-2222-3333-4444-555555555555",
			"name": "Valve",
			"entries": []any{
				map[string]any{"key": "open", "value": 1, "name": "Open"},
			},
		}
	}

	DescribeTable("Should decode the enumeration of an ICD file and keep its key",
		func(ctx SpecContext, version imex.Version) {
			got := MustSucceed(versions.DecodeBody(ctx, version, body()))
			Expect(got.Key.String()).To(Equal("11111111-2222-3333-4444-555555555555"))
			Expect(got.Name).To(Equal("Valve"))
			Expect(got.Entries).To(HaveExactElements(HaveField("Name", "Open")))
		},
		Entry("at the version of 0.62", imex.Version(0)),
		Entry("at the latest version", versions.Latest),
	)

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeBody(ctx, 99, body())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("version 99")),
		))
	})
})
