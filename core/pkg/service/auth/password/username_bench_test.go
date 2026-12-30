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
	"context"
	"io"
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

func closeOnCleanup(b *testing.B, c io.Closer) {
	b.Helper()
	b.Cleanup(func() {
		if err := c.Close(); err != nil {
			b.Error(err)
		}
	})
}

// openBench opens a service with weak hashes and stores one password for "Alice".
func openBench(b *testing.B) (*password.Service, *gorp.DB, password.Key) {
	b.Helper()
	ctx := context.Background()
	msgpack.RegisterUUID()
	db := gorp.Wrap(memkv.New())
	closeOnCleanup(b, db)
	stop := testutil.GoRun(ctx, db.Run)
	b.Cleanup(func() {
		if err := stop(); err != nil {
			b.Error(err)
		}
	})
	users, err := gorp.OpenTable(ctx, gorp.TableConfig[user.Key, *user.User]{
		DB:   db,
		Name: string(resource.TypeUser),
	})
	if err != nil {
		b.Fatal(err)
	}
	closeOnCleanup(b, users)
	svc, err := password.OpenService(ctx, password.ServiceConfig{
		Cipher:     secrettestutil.NewCipher(),
		DB:         db,
		WeakHashes: new(true),
	})
	if err != nil {
		b.Fatal(err)
	}
	closeOnCleanup(b, svc)
	u := user.User{Key: uuid.New(), Name: "alice"}
	if err = users.NewCreate().Entry(&u).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	h, err := svc.Hash(ctx, "synnax-password")
	if err != nil {
		b.Fatal(err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Set(ctx, u.ResourceID(), "Alice", h)
	}); err != nil {
		b.Fatal(err)
	}
	var p password.Password
	if err = svc.NewRetrieve().
		Where(password.MatchSubjects(u.ResourceID())).
		Entry(&p).
		Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	return svc, db, p.Key
}

func BenchmarkRename(b *testing.B) {
	svc, db, key := openBench(b)
	ctx := context.Background()
	names := [2]string{"Alice-Operator", "Alice"}
	i := 0
	for b.Loop() {
		act := password.NewSetUsernameAction(
			password.SetUsernamePayload{Username: names[i%2]},
		)
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, act)
		}); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkAuthenticate(b *testing.B) {
	for _, username := range []string{"Alice", "ALICE"} {
		b.Run(username, func(b *testing.B) {
			svc, _, _ := openBench(b)
			ctx := context.Background()
			proof := auth.Proof{Variant: auth.PasswordProof{
				Credentials: auth.Credentials{
					Username: username,
					Password: "synnax-password",
				},
			}}
			for b.Loop() {
				if _, err := svc.Authenticate(ctx, proof); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
