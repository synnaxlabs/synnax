// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/auth/password/versions/v0"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"golang.org/x/crypto/bcrypt"
)

var _ = Describe("NewEncrypt", func() {
	It("Should encrypt each stored hash under the key of its password", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		hashes := map[string][]byte{
			"argon2id": []byte("$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$a2V5"),
			"bcrypt": MustSucceed(
				bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
			),
			"pbkdf2": []byte("$pbkdf2-sha512$i=210000$c2FsdA$a2V5"),
		}
		stored := make(map[v0.Key][]byte, len(hashes))
		for _, hash := range hashes {
			p := v0.Password{Key: uuid.New(), Hash: hash}
			stored[p.Key] = hash
			Expect(gorp.WrapWriter[v0.Key, *v0.Password](db).Set(ctx, &p)).
				To(Succeed())
		}
		aead := secrettestutil.NewCipher()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "test",
			Migrations: []gorp.Migration{v0.NewEncrypt(aead)},
		})).To(Succeed())
		var migrated []v0.Password
		Expect(gorp.BindValues(gorp.NewRetrieve[v0.Key, *v0.Password](), &migrated).
			Exec(ctx, db)).To(Succeed())
		Expect(migrated).To(HaveLen(len(hashes)))
		for _, p := range migrated {
			Expect(aead.Open(nil, nil, p.Hash, p.Key[:])).To(Equal(stored[p.Key]))
			other := uuid.New()
			Expect(aead.Open(nil, nil, p.Hash, other[:])).Error().
				To(MatchError(ContainSubstring("message authentication failed")))
		}
	})
})
