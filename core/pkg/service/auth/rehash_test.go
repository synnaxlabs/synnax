// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Rehasher", func() {
	var (
		errGone = errors.New("gone")
		table   *gorp.Table[auth.SessionKey, *auth.Session]
		r       auth.Rehasher[auth.SessionKey, *auth.Session]
		key     auth.SessionKey
	)
	BeforeEach(func(ctx SpecContext) {
		table = MustOpen(gorp.OpenTable(
			ctx,
			gorp.TableConfig[auth.SessionKey, *auth.Session]{DB: db},
		))
		r = auth.Rehasher[auth.SessionKey, *auth.Session]{
			Table: table,
			Hash:  func(s *auth.Session) *[]byte { return &s.Hash },
			Gone:  errGone,
		}
		session := auth.Session{Key: uuid.New(), Hash: []byte("old")}
		key = session.Key
		Expect(table.NewCreate().Entry(&session).Exec(ctx, db)).To(Succeed())
	})
	stored := func(ctx SpecContext) []byte {
		GinkgoHelper()
		var s auth.Session
		Expect(gorp.BindValue(table.NewRetrieve().
			Where(gorp.MatchKeys[auth.SessionKey, *auth.Session](key)), &s).
			Exec(ctx, db)).To(Succeed())
		return s.Hash
	}
	It("Should store the new hash when the entry holds the checked one", func(
		ctx SpecContext,
	) {
		Expect(r.Rehash(ctx, db, key, []byte("old"), []byte("new"))).To(Succeed())
		Expect(stored(ctx)).To(Equal([]byte("new")))
	})
	It("Should keep a hash that changed after the check", func(ctx SpecContext) {
		Expect(r.Rehash(ctx, db, key, []byte("other"), []byte("new"))).To(Succeed())
		Expect(stored(ctx)).To(Equal([]byte("old")))
	})
	It("Should return Gone when the entry was deleted", func(ctx SpecContext) {
		Expect(table.NewDelete().
			Where(gorp.MatchKeys[auth.SessionKey, *auth.Session](key)).
			Exec(ctx, db)).To(Succeed())
		Expect(r.Rehash(ctx, db, key, []byte("old"), []byte("new"))).
			To(MatchError(errGone))
	})
})
