// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Hash", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = newEnv(ctx) })

	hash := func(ctx SpecContext, keys ...secret.Key) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(e.svc.Hash(ctx, e.db, &h, keys...)).To(Succeed())
		return h.Sum()
	}
	apply := func(ctx SpecContext, key secret.Key, a secret.Action) {
		GinkgoHelper()
		e.now = e.now.Add(telem.Second)
		Expect(e.write(ctx, func(w secret.Writer) error {
			_, err := w.Apply(ctx, key, a)
			return err
		})).To(Succeed())
	}

	It("Should read the secret table", func() {
		Expect(secret.HashedTables()).To(Equal([]string{"secret"}))
	})

	It("Should change when the value of a secret is replaced", func(ctx SpecContext) {
		key := e.createStored(ctx, "Password", "a").Base().Key
		before := hash(ctx, key)
		apply(ctx, key, secret.NewReplaceValueAction(
			secret.ReplaceValuePayload{Value: "b"},
		))
		Expect(hash(ctx, key)).ToNot(Equal(before))
	})

	It("Should not change when a secret is renamed", func(ctx SpecContext) {
		key := e.createStored(ctx, "Password", "a").Base().Key
		before := hash(ctx, key)
		apply(ctx, key, secret.NewSetAction(
			secret.SetPayload{Path: []string{"name"}, Value: "Login"},
		))
		Expect(hash(ctx, key)).To(Equal(before))
	})

	It("Should not depend on the value of a secret", func(ctx SpecContext) {
		Expect(hash(ctx, e.createStored(ctx, "One", "a").Base().Key)).
			To(Equal(hash(ctx, e.createStored(ctx, "Two", "b").Base().Key)))
	})

	It("Should hash a missing secret apart from one that exists", func(
		ctx SpecContext,
	) {
		key := e.createStored(ctx, "Password", "a").Base().Key
		Expect(hash(ctx, uuid.New())).ToNot(Equal(hash(ctx, key)))
	})
})
