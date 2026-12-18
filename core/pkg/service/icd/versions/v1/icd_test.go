// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ICD", func() {
	Describe("GorpKey", func() {
		It("Should return the ICD's key", func() {
			k := uuid.New()
			Expect(v1.ICD{Key: k}.GorpKey()).To(Equal(k))
		})
	})

	Describe("Message", func() {
		ic := v1.ICD{Messages: []v1.Message{
			{Key: uuid.New(), Name: "status"},
			{Key: uuid.New(), Name: "fault"},
		}}

		It("Should return the message with a key", func() {
			m := MustBeOK(ic.Message(ic.Messages[1].Key))
			Expect(m.Name).To(Equal("fault"))
		})

		It("Should return false when no message has the key", func() {
			_, ok := ic.Message(uuid.New())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("ResourceID", func() {
		It("Should return the ICD resource identifier", func() {
			k := uuid.New()
			Expect(v1.ICD{Key: k}.ResourceID()).To(Equal(resource.ID{
				Type: resource.TypeICD, Key: k.String(),
			}))
		})
	})
})
