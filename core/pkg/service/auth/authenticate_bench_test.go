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
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openAuthBench opens a session service over a new database with a user whose password
// is "synnax-password" and username is "bench", and returns the service and the user's
// API key.
func openAuthBench(b *testing.B) (*auth.Service, string) {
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
		Cipher:     secrettestutil.NewCipher(),
		DB:         db,
		WeakHashes: new(true),
	})
	if err != nil {
		b.Fatal(err)
	}
	closers = append(closers, pw.Close)
	keys, err := apikey.OpenService(ctx, apikey.ServiceConfig{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	closers = append(closers, keys.Close)
	svc, err := auth.OpenService(ctx, auth.ServiceConfig{
		DB:             db,
		Authenticators: auth.Authenticators{Password: pw, APIKey: keys},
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
	return svc, createBenchCredentials(b, db, pw, keys, u.ResourceID())
}

// createBenchCredentials gives subject the password "synnax-password" with the username
// "bench", and returns a new API key of subject.
func createBenchCredentials(
	b *testing.B,
	db *gorp.DB,
	pw *password.Service,
	keys *apikey.Service,
	subject resource.ID,
) string {
	b.Helper()
	ctx := b.Context()
	h, err := pw.Hash(ctx, "synnax-password")
	if err != nil {
		b.Fatal(err)
	}
	var token string
	if err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		if err = pw.NewWriter(tx).Set(ctx, subject, "bench", h); err != nil {
			return err
		}
		_, token, err = keys.NewWriter(tx).
			Create(ctx, subject, "bench", apikey.Expiry{})
		return err
	}); err != nil {
		b.Fatal(err)
	}
	return token
}

// logInBench logs in as the user of openAuthBench and returns the token of the session.
// It is not inlined, because the stack frame of a benchmark can change its time.
//
//go:noinline
func logInBench(b *testing.B, svc *auth.Service) string {
	b.Helper()
	_, token, err := svc.LogIn(b.Context(), auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: "bench", Password: "synnax-password"},
	}}, auth.Origin{Client: "Console on macOS", Address: "192.0.2.7"})
	if err != nil {
		b.Fatal(err)
	}
	return token
}

// BenchmarkAuthenticate measures the check of a session token that each request runs.
func BenchmarkAuthenticate(b *testing.B) {
	svc, _ := openAuthBench(b)
	ctx := b.Context()
	token := logInBench(b, svc)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Authenticate(ctx, token); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkLogIn measures a login by each method, from the proof to the stored session.
func BenchmarkLogIn(b *testing.B) {
	svc, key := openAuthBench(b)
	for _, bb := range []struct {
		name  string
		proof auth.Proof
	}{
		{"password", auth.Proof{Variant: auth.PasswordProof{
			Credentials: auth.Credentials{Username: "bench", Password: "synnax-password"},
		}}},
		{"api_key", auth.Proof{Variant: auth.APIKeyProof{
			APIKeyCredentials: auth.APIKeyCredentials{Key: key},
		}}},
	} {
		b.Run(bb.name, func(b *testing.B) {
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := svc.LogIn(ctx, bb.proof, auth.Origin{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
