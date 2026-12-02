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
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AuthedCtx", func() {
	It("Should install the user as the request subject", func(ctx SpecContext) {
		u := user.User{Key: uuid.New(), Name: "author"}
		Expect(auth.GetSubject(AuthedCtx(ctx, u))).To(Equal(u.ResourceID()))
	})
})

var _ = Describe("SubjectCtx", func() {
	It("Should install the subject as the request subject", func(ctx SpecContext) {
		subject := rack.NewKey(1, 2).ResourceID()
		Expect(auth.GetSubject(SubjectCtx(ctx, subject))).To(Equal(subject))
	})
})

var _ = Describe("StreamDispatchKeys", func() {
	It(
		"Should return the dispatch key of the next action batch",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			svc := MustOpenContext(svctestutil.OpenLayer(ctx, node))
			svctestutil.StartLayer(svc)
			next := StreamDispatchKeys(ctx, node.DB, svc, "sy_label_action_set")
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).
					WithDispatchKey("dk-stream").
					Create(ctx, &label.Label{
						Name:  "Streamed",
						Color: color.Ref{Variant: color.FixedRef{}},
					})
			})).To(Succeed())
			Expect(next()).To(Equal("dk-stream"))
		},
	)
})
