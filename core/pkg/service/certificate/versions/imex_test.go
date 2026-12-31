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
	"github.com/synnaxlabs/synnax/pkg/service/certificate/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const fields = `,"source":"file","path":"plant.pem"`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"certificate","name":"Main","key":%q%s}`,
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
		Expect(got.Base().Key).To(Equal(uuid.Nil()))
		Expect(got.Base().Name).To(Equal("Main"))
		Expect(got.Variant).To(HaveField("Path", "plant.pem"))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, fields))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("and the file has version 99")),
			))
	})

	It("Should refuse a file with a private key and not repeat the key", func(
		ctx SpecContext,
	) {
		file := read(1, `,"source":"stored","pem":"","private_key_pem":"hunter2"`)
		Expect(versions.DecodeImExEnvelope(ctx, file)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"private_key_pem: a file cannot hold a private key",
			)),
			Not(MatchError(ContainSubstring("hunter2"))),
		))
	})
})
