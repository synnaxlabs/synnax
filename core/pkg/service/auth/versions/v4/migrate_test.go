// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("v3 -> v4 Session migration", func() {
	It("Should keep each field and leave the origin empty", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		old := v3.Session{
			Key:               uuid.New(),
			Hash:              []byte("hash"),
			Subject:           resource.ID{Type: resource.TypeUser, Key: "u"},
			Credential:        uuid.New(),
			CredentialVersion: 3,
			LastActive:        7,
		}
		Expect(gorp.WrapWriter[v3.SessionKey, *v3.Session](db).Set(ctx, &old)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Session",
			Migrations: []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var s v4.Session
		Expect(gorp.BindValue(gorp.NewRetrieve[v4.SessionKey, *v4.Session]().
			Where(gorp.MatchKeys[v4.SessionKey, *v4.Session](old.Key)), &s).
			Exec(ctx, db)).To(Succeed())
		Expect(s).To(Equal(v4.Session{
			Key:               old.Key,
			Hash:              old.Hash,
			Subject:           old.Subject,
			Credential:        old.Credential,
			CredentialVersion: old.CredentialVersion,
			LastActive:        old.LastActive,
		}))
	})
})
