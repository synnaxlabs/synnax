// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package git_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	It("Should refuse a configuration with no database", func(ctx SpecContext) {
		Expect(git.OpenService(ctx, git.ServiceConfig{})).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should keep the repository when it opens again", func(ctx SpecContext) {
		stored := map[string]string{"synnax.json": "{}\n"}
		hash := commit(ctx, "main", git.Change{Files: stored})
		Expect(svc.Close()).To(Succeed())
		svc = MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: db, Clock: clock}))
		Expect(tryHead(ctx, "main")).To(Equal(hash))
		Expect(files(ctx, hash)).To(Equal(stored))
	})

	Describe("Observe", func() {
		It("Should tell which branch moved", func(ctx SpecContext) {
			var moved []git.Ref
			DeferCleanup(svc.Observe().OnChange(func(
				_ context.Context,
				r gorp.TxReader[string, *git.Ref],
			) {
				for c := range r {
					moved = append(moved, *c.Value)
				}
			}))
			change := git.Change{Files: map[string]string{"synnax.json": "{}\n"}}
			head := commit(ctx, "main", change)
			Expect(moved).To(Equal([]git.Ref{{Name: "refs/heads/main", Hash: head}}))
			commit(ctx, "main", change)
			Expect(moved).To(HaveLen(1))
		})
	})
})
