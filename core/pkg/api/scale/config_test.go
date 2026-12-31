// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiscale "github.com/synnaxlabs/synnax/pkg/api/scale"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	It("Should refuse a config with no scale service", func() {
		Expect(apiscale.ServiceConfig{}.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("scale: must be non-nil")),
		))
	})

	Describe("Override", func() {
		It("Should take the other config's service when set", func() {
			other := apiscale.ServiceConfig{Scale: &scale.Service{}}
			merged := apiscale.ServiceConfig{}.Override(other)
			Expect(merged.Scale).To(BeIdenticalTo(other.Scale))
		})

		It("Should keep the receiver's service when the other's is nil", func() {
			cfg := apiscale.ServiceConfig{Scale: &scale.Service{}}
			merged := cfg.Override(apiscale.ServiceConfig{})
			Expect(merged.Scale).To(BeIdenticalTo(cfg.Scale))
		})
	})

	It("Should refuse to open a service with no scale service", func() {
		Expect(apiscale.NewService()).Error().
			To(MatchError(ContainSubstring("scale: must be non-nil")))
	})
})
