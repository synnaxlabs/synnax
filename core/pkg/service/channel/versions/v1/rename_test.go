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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Staged renames", func() {
	var (
		pressure = resource.ID{Type: resource.TypeChannel, Key: "1048577"}
		stand    = resource.ID{
			Type: resource.TypeGroup,
			Key:  "5b7c1f2a-9e44-4c1b-8a55-2f6b0e9d4c71",
		}
	)

	It("Should keep the first name and reason of a resource that the upgrade renames "+
		"twice", func(ctx SpecContext) {
		kv := DeferClose(memkv.New())
		Expect(v1.StageRename(ctx, kv, pressure, "pt.01", v1.ReasonSeparator)).
			To(Succeed())
		Expect(v1.StageRename(ctx, kv, stand, "Stand A", v1.ReasonRepeat)).To(Succeed())
		Expect(
			v1.StageRename(ctx, kv, pressure, "pt_01", v1.ReasonRepeat),
		).To(Succeed())
		Expect(MustSucceed(v1.StagedRenames(kv))).To(Equal([]v1.StagedRename{
			{ID: pressure, From: "pt.01", Reason: v1.ReasonSeparator},
			{ID: stand, From: "Stand A", Reason: v1.ReasonRepeat},
		}))
	})

	It("Should keep an old name that holds any byte", func(ctx SpecContext) {
		kv := DeferClose(memkv.New())
		Expect(v1.StageRename(ctx, kv, pressure, "\x00pt\xff", v1.ReasonInvalidBytes)).
			To(Succeed())
		Expect(MustSucceed(v1.StagedRenames(kv))).To(Equal([]v1.StagedRename{
			{ID: pressure, From: "\x00pt\xff", Reason: v1.ReasonInvalidBytes},
		}))
	})

	It("Should delete every staged rename", func(ctx SpecContext) {
		kv := DeferClose(memkv.New())
		Expect(v1.StageRename(ctx, kv, pressure, "pt.01", v1.ReasonSeparator)).
			To(Succeed())
		Expect(v1.StageRename(ctx, kv, stand, "Stand A", v1.ReasonRepeat)).To(Succeed())
		Expect(v1.ClearRenames(ctx, kv)).To(Succeed())
		Expect(MustSucceed(v1.StagedRenames(kv))).To(BeEmpty())
	})

	It("Should delete only the staged rename of one resource", func(ctx SpecContext) {
		kv := DeferClose(memkv.New())
		Expect(v1.StageRename(ctx, kv, pressure, "pt.01", v1.ReasonSeparator)).
			To(Succeed())
		Expect(v1.StageRename(ctx, kv, stand, "Stand A", v1.ReasonRepeat)).To(Succeed())
		Expect(v1.UnstageRename(ctx, kv, pressure)).To(Succeed())
		Expect(v1.UnstageRename(ctx, kv, pressure)).To(Succeed())
		Expect(MustSucceed(v1.StagedRenames(kv))).To(Equal([]v1.StagedRename{
			{ID: stand, From: "Stand A", Reason: v1.ReasonRepeat},
		}))
	})
})
