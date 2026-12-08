// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
)

var _ = Describe("Dispatch", func() {
	It("Should broadcast a create", func(ctx SpecContext) {
		rec := &Recorder[role.Key, role.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		created := role.Role{Name: "viewer"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx, true).Create(ctx, &created)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx, true).Delete(ctx, created.Key)
			})).To(Succeed())
		})
		Expect(rec.Snapshot()).To(HaveExactElements(HaveField(
			"Actions",
			Equal([]role.Action{
				role.NewCreateAction(role.CreatePayload{Role: created}),
			}),
		)))
	})
})
