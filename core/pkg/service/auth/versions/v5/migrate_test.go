// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("v4 -> v5 Session migration", func() {
	It("Should keep each field and leave the origin empty", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		old := v4.Session{
			Key:               uuid.New(),
			Hash:              []byte("hash"),
			Subject:           resource.ID{Type: resource.TypeUser, Key: "u"},
			Credential:        uuid.New(),
			CredentialVersion: 3,
			LastActive:        7,
		}
		Expect(gorp.WrapWriter[v4.SessionKey, *v4.Session](db).Set(ctx, &old)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Session",
			Migrations: []gorp.Migration{v5.Migration},
		})).To(Succeed())
		var s v5.Session
		Expect(gorp.BindValue(gorp.NewRetrieve[v5.SessionKey, *v5.Session]().
			Where(gorp.MatchKeys[v5.SessionKey, *v5.Session](old.Key)), &s).
			Exec(ctx, db)).To(Succeed())
		Expect(s).To(Equal(v5.Session{
			Key:               old.Key,
			Hash:              old.Hash,
			Subject:           old.Subject,
			Credential:        old.Credential,
			CredentialVersion: old.CredentialVersion,
			LastActive:        old.LastActive,
		}))
	})
})
