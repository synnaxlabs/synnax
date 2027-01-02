// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Create", func() {
	It("Should store the text style", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc := MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		s := Create(ctx, db, svc, text.Style{Name: "Alarm", Size: 20, Weight: 700})
		Expect(s.Key).ToNot(BeZero())
		var res text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(s.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res).To(Equal(s))
	})
})

var _ = Describe("Ref", func() {
	It("Should return a named reference to the key of the text style", func() {
		s := text.Style{Key: uuid.New()}
		Expect(Ref(s)).To(Equal(text.Ref{Variant: text.NamedRef{Key: s.Key}}))
	})
})

var _ = Describe("Fixed", func() {
	It("Should return a reference with the size and the weight", func() {
		Expect(Fixed(13, 400)).To(Equal(text.Ref{
			Variant: text.FixedRef{Size: 13, Weight: 400},
		}))
	})
})

var _ = Describe("Builtin", func() {
	It("Should return a reference to the built-in text style", func() {
		Expect(Builtin("Title")).To(Equal(Ref(text.Builtins()[0])))
	})
})
