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
	It("Should keep each session as a full session", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stored := v3.Session{
			Key:               uuid.New(),
			Hash:              []byte{1, 2},
			Subject:           resource.ID{Type: resource.TypeUser, Key: "alice"},
			Credential:        uuid.New(),
			CredentialVersion: 7,
			LastActive:        5,
		}
		Expect(gorp.WrapWriter[v3.SessionKey, *v3.Session](db).
			Set(ctx, &stored)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Session",
			Migrations: []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var sessions []v4.Session
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v4.SessionKey, *v4.Session](), &sessions).
				Exec(ctx, db),
		).To(Succeed())
		Expect(sessions).To(ConsistOf(v4.Session{
			Key:               stored.Key,
			Hash:              stored.Hash,
			Subject:           stored.Subject,
			Credential:        stored.Credential,
			CredentialVersion: 7,
			LastActive:        5,
		}))
	})
})
