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
	"testing"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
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
	svc, err := password.OpenService(ctx, password.ServiceConfig{
		DB:     db,
		Cipher: secrettestutil.NewCipher(),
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
	h, err := svc.Hash("secret")
	if err != nil {
		b.Fatal(err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Set(ctx, u.ResourceID(), "bench", h)
	}); err != nil {
		b.Fatal(err)
	}
	return svc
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
