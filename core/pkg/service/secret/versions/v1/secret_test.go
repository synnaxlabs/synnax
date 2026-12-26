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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v1 "github.com/synnaxlabs/synnax/pkg/service/secret/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Secret", func() {
	var (
		key    uuid.UUID
		stored v1.Secret
		file   v1.Secret
	)
	BeforeEach(func() {
		key = uuid.New()
		stored = v1.Secret{
			Variant: v1.StoredSecret{Base: v1.Base{Key: key, Name: "Password"}},
		}
		file = v1.Secret{
			Variant: v1.FileSecret{Base: v1.Base{Key: key, Name: "Key"}, Filename: "k"},
		}
	})

	Describe("Source", func() {
		It("Should return the source of each variant", func() {
			Expect(stored.Source()).To(Equal(v1.SourceStored))
			Expect(file.Source()).To(Equal(v1.SourceFile))
		})
		It("Should return an empty source for a secret with no variant", func() {
			Expect(v1.Secret{}.Source()).To(BeEmpty())
		})
	})

	Describe("ExportBody", func() {
		body := func(s v1.Secret) string {
			GinkgoHelper()
			return string(MustSucceed(json.Marshal(s.ExportBody())))
		}
		It("Should hold the source and no value of a stored secret", func() {
			stored.Variant = v1.StoredSecret{
				Base: v1.Base{Key: key, Name: "Password"}, Value: []byte("hunter2"),
			}
			Expect(body(stored)).To(MatchJSON(`{"source":"stored","key":"` +
				key.String() + `","name":"Password","updated":"0"}`))
		})
		It("Should hold the source and the filename of a file secret", func() {
			Expect(body(file)).To(SatisfyAll(
				ContainSubstring(`"source":"file"`), ContainSubstring(`"filename":"k"`),
			))
		})
		It("Should be nil for a secret with no variant", func() {
			Expect(v1.Secret{}.ExportBody()).To(BeNil())
		})
	})

	Describe("GorpKey", func() {
		It("Should return the key of the secret", func() {
			Expect(stored.GorpKey()).To(Equal(key))
		})
	})

	Describe("ResourceID", func() {
		It("Should return a secret resource ID with the key", func() {
			Expect(stored.ResourceID()).To(Equal(resource.ID{
				Type: resource.TypeSecret,
				Key:  key.String(),
			}))
		})
	})
})
