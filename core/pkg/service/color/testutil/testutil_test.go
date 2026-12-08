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
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	. "github.com/synnaxlabs/synnax/pkg/service/color/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("CreateNamed", func() {
	It(
		"Should store a named color with the name and light color",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
				DB:        db,
				NameRules: channeltestutil.NameRules(),
			}))
			svc := MustOpen(color.OpenService(ctx, color.ServiceConfig{
				DB:    db,
				Group: groups,
			}))
			n := CreateNamed(ctx, db, svc, "Fault", "#ff0000")
			Expect(n.Key).ToNot(BeZero())
			var res color.Named
			Expect(svc.NewRetrieve().
				Where(color.MatchKeys(n.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Name).To(Equal("Fault"))
			Expect(res.Light).To(Equal(MustSucceed(xcolor.Parse("#ff0000"))))
		},
	)
})

var _ = Describe("Ref", func() {
	It("Should return a named reference to the key of the color", func() {
		n := color.Named{Key: uuid.New()}
		Expect(Ref(n)).To(Equal(&color.Ref{Variant: color.NamedRef{Key: n.Key}}))
	})
})
