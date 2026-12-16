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
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openAuthBench opens a session service over a new database, and logs in a user whose
// password is "secret" and username is "bench".
func openAuthBench(b *testing.B) *auth.Service {
	b.Helper()
	msgpack.RegisterUUID()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	closers := make([]func() error, 0, 5)
	closers = append(closers, db.Close, testutil.GoRun(ctx, db.Run))
	b.Cleanup(func() {
		errs := make([]error, 0, len(closers))
		for _, c := range slices.Backward(closers) {
			errs = append(errs, c())
		}
		if err := errors.Join(errs...); err != nil {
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
	closers = append(closers, users.Close)
	pw, err := password.OpenService(ctx, password.ServiceConfig{
		DB:         db,
		WeakHashes: new(true),
	})
	if err != nil {
		b.Fatal(err)
	}
	closers = append(closers, pw.Close)
	svc, err := auth.OpenService(ctx, auth.ServiceConfig{
		DB:             db,
		Authenticators: auth.Authenticators{Password: pw},
		IdleTimeout:    time.Hour,
	})
	if err != nil {
		b.Fatal(err)
	}
	closers = append(closers, svc.Close)
	u := user.User{Key: uuid.New(), Name: "bench"}
	if err = users.NewCreate().Entry(&u).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	h, err := pw.Hash("secret")
	if err != nil {
		b.Fatal(err)
	}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return pw.NewWriter(tx).Set(ctx, u.ResourceID(), "bench", h)
	}); err != nil {
		b.Fatal(err)
	}
	return svc
}

// BenchmarkAuthenticate measures the check of a session token that each request runs.
func BenchmarkAuthenticate(b *testing.B) {
	svc := openAuthBench(b)
	ctx := b.Context()
	_, token, err := svc.LogIn(ctx, auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: "bench", Password: "secret"},
	}})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err = svc.Authenticate(ctx, token); err != nil {
			b.Fatal(err)
		}
	}
}
