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
	"crypto/pbkdf2"
	"crypto/sha256"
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
	"golang.org/x/crypto/bcrypt"
)

// openPasswordBench opens a service that makes hashes at full strength, and stores the
// password "synnax-password" with the username "bench".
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
	if err = users.NewCreate().Entry(&u).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	h, err := svc.Hash(ctx, "synnax-password")
	if err != nil {
		b.Fatal(err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Set(ctx, u.ResourceID(), "bench", h)
	}); err != nil {
		b.Fatal(err)
	}
	createLegacyPasswords(b, db, users, aead)
	return svc
}

// legacyHashes returns hashes of "synnax-password" that earlier releases stored, by
// username: Argon2id, bcrypt, and PBKDF2 with HMAC-SHA-256, each at the parameters it
// had.
func legacyHashes(b *testing.B) map[string][]byte {
	b.Helper()
	salt := []byte("0123456789abcdef")
	encode := base64.RawStdEncoding.EncodeToString
	sha256Key, err := pbkdf2.Key(
		sha256.New,
		"synnax-password",
		salt,
		600_000,
		sha256.Size,
	)
	if err != nil {
		b.Fatal(err)
	}
	bcryptHash, err := bcrypt.GenerateFromPassword(
		[]byte("synnax-password"),
		bcrypt.DefaultCost,
	)
	if err != nil {
		b.Fatal(err)
	}
	return map[string][]byte{
		"argon2id": fmt.Appendf(nil,
			"$argon2id$v=%d$m=19456,t=2,p=1$%s$%s",
			argon2.Version,
			encode(salt),
			encode(argon2.IDKey([]byte("synnax-password"), salt, 2, 19*1024, 1, 32)),
		),
		"bcrypt": bcryptHash,
		"pbkdf2-sha256": fmt.Appendf(nil,
			"$pbkdf2-sha256$i=600000$%s$%s",
			encode(salt),
			encode(sha256Key),
		),
	}
}

// createLegacyPasswords stores each hash of legacyHashes for a new user, with the
// algorithm as the username.
func createLegacyPasswords(
	b *testing.B,
	db *gorp.DB,
	users *gorp.Table[user.Key, *user.User],
	aead cipher.AEAD,
) {
	b.Helper()
	ctx := b.Context()
	for username, hash := range legacyHashes(b) {
		u := user.User{Key: uuid.New(), Name: username}
		if err := users.NewCreate().Entry(&u).Exec(ctx, db); err != nil {
			b.Fatal(err)
		}
		key := uuid.New()
		if err := gorp.WrapWriter[password.Key, *password.Password](db).Set(
			ctx,
			&password.Password{
				Key:      key,
				Subject:  u.ResourceID(),
				Username: username,
				Hash:     aead.Seal(nil, nil, hash, key[:]),
			},
		); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFailedLogin measures a login with a wrong password for an unknown username,
// a current hash, and each hash that earlier releases stored.
func BenchmarkFailedLogin(b *testing.B) {
	svc := openPasswordBench(b)
	for _, bb := range []struct{ name, username string }{
		{"unknown", "unknown"},
		{"pbkdf2-sha512", "bench"},
		{"argon2id", "argon2id"},
		{"bcrypt", "bcrypt"},
		{"pbkdf2-sha256", "pbkdf2-sha256"},
	} {
		b.Run(bb.name, func(b *testing.B) {
			ctx := b.Context()
			proof := auth.Proof{Variant: auth.PasswordProof{
				Credentials: auth.Credentials{Username: bb.username, Password: "wrong"},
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
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Hash(ctx, "synnax-password"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkVerify measures the check of a password that each login runs.
func BenchmarkVerify(b *testing.B) {
	svc := openPasswordBench(b)
	ctx := b.Context()
	proof := auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: "bench", Password: "synnax-password"},
	}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Authenticate(ctx, proof); err != nil {
			b.Fatal(err)
		}
	}
}
