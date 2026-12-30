// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apitext "github.com/synnaxlabs/synnax/pkg/api/text"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no text service", func() {
		Expect(apitext.ServiceConfig{}.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("text: must be non-nil")),
		))
	})

	Describe("Override", func() {
		It("Should take the other config's service when set", func() {
			other := apitext.ServiceConfig{Text: &text.Service{}}
			merged := apitext.ServiceConfig{}.Override(other)
			Expect(merged.Text).To(BeIdenticalTo(other.Text))
		})

		It("Should keep the receiver's service when the other's is nil", func() {
			cfg := apitext.ServiceConfig{Text: &text.Service{}}
			merged := cfg.Override(apitext.ServiceConfig{})
			Expect(merged.Text).To(BeIdenticalTo(cfg.Text))
		})
	})

	It("Should refuse to open a service with no text service", func() {
		Expect(apitext.NewService()).Error().
			To(MatchError(ContainSubstring("text: must be non-nil")))
	})
})
