// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password_test

import (
	"crypto/cipher"
	"encoding/base64"
	"fmt"
	"testing"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"golang.org/x/crypto/argon2"
)

// openPasswordBench opens a service that makes hashes at full strength, and stores the
// password "secret" with the username "bench".
func openPasswordBench(b *testing.B) *password.Service {
	b.Helper()
	msgpack.RegisterUUID()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	stop := testutil.GoRun(ctx, db.Run)
	users, err := gorp.OpenTable(ctx, gorp.TableConfig[user.Key, *user.User]{
		DB:   db,
		Name: string(resource.TypeUser),
	})
	if err != nil {
		b.Fatal(err)
	}
	aead := secrettestutil.NewCipher()
	svc, err := password.OpenService(ctx, password.ServiceConfig{
		DB:     db,
		Cipher: aead,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := svc.Close(); err != nil {
			b.Error(err)
		}
		if err := users.Close(); err != nil {
			b.Error(err)
		}
		if err := stop(); err != nil {
			b.Error(err)
		}
		if err := db.Close(); err != nil {
			b.Error(err)
		}
	})
	u := user.User{Key: uuid.New(), Name: "bench"}
	legacy := user.User{Key: uuid.New(), Name: "legacy"}
	for _, entry := range []*user.User{&u, &legacy} {
		if err = users.NewCreate().Entry(entry).Exec(ctx, db); err != nil {
			b.Fatal(err)
		}
	}
	h, err := svc.Hash("secret")
	if err != nil {
		b.Fatal(err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Set(ctx, u.ResourceID(), "bench", h)
	}); err != nil {
		b.Fatal(err)
	}
	createLegacyPassword(b, db, aead, legacy.ResourceID())
	return svc
}

// createLegacyPassword stores the password "secret" with the username "legacy" for
// subject, as an Argon2id hash at the parameters of earlier releases.
func createLegacyPassword(
	b *testing.B,
	db *gorp.DB,
	aead cipher.AEAD,
	subject resource.ID,
) {
	b.Helper()
	salt := []byte("0123456789abcdef")
	key := uuid.New()
	hash := fmt.Appendf(nil,
		"$argon2id$v=%d$m=19456,t=2,p=1$%s$%s",
		argon2.Version,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(
			argon2.IDKey([]byte("secret"), salt, 2, 19*1024, 1, 32),
		),
	)
	if err := gorp.WrapWriter[password.Key, *password.Password](db).Set(
		b.Context(),
		&password.Password{
			Key:      key,
			Subject:  subject,
			Username: "legacy",
			Hash:     aead.Seal(nil, nil, hash, key[:]),
		},
	); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkFailedLogin measures a login with a wrong password for an unknown username,
// a PBKDF2 hash, and an Argon2id hash of an earlier release.
func BenchmarkFailedLogin(b *testing.B) {
	svc := openPasswordBench(b)
	for _, username := range []string{"unknown", "bench", "legacy"} {
		b.Run(username, func(b *testing.B) {
			ctx := b.Context()
			proof := auth.Proof{Variant: auth.PasswordProof{
				Credentials: auth.Credentials{Username: username, Password: "wrong"},
			}}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := svc.Authenticate(ctx, proof); !errors.Is(
					err,
					auth.ErrInvalidCredentials,
				) {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkHash measures the hash that each new password takes.
func BenchmarkHash(b *testing.B) {
	svc := openPasswordBench(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Hash("secret"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkVerify measures the check of a password that each login runs.
func BenchmarkVerify(b *testing.B) {
	svc := openPasswordBench(b)
	ctx := b.Context()
	proof := auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: "bench", Password: "secret"},
	}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Authenticate(ctx, proof); err != nil {
			b.Fatal(err)
		}
	}
}
