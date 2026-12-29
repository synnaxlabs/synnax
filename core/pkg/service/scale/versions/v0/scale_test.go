// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v0 "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
)

var _ = Describe("Scale", func() {
	var (
		key uuid.UUID
		s   v0.Scale
	)
	BeforeEach(func() {
		key = uuid.New()
		s = v0.Scale{Key: key, Name: "PT-104"}
	})

	Describe("GorpKey", func() {
		It("Should return the key of the scale", func() {
			Expect(s.GorpKey()).To(Equal(key))
		})
	})

	Describe("ResourceID", func() {
		It("Should return the scale resource with the key", func() {
			Expect(s.ResourceID()).To(Equal(resource.ID{
				Type: resource.TypeScale,
				Key:  key.String(),
			}))
		})
	})
})
