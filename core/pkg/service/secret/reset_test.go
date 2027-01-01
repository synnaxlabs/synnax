// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var errStore = errors.New("store failed")

var _ = Describe("ResetEncryptionKey", func() {
	const other = "sy_other_data_key"
	var (
		db *gorp.DB
		k  secret.EncryptionKey
	)
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		k = secret.NewEncryptionKey()
	})
	pending := func() bool {
		GinkgoHelper()
		return MustSucceed(secret.ResetPending(db))
	}
	It("Should change nothing when the key opens each data key", func(
		ctx SpecContext,
	) {
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
		a := MustSucceed(secret.OpenCipher(ctx, db, k, other))
		sealed := a.Seal(nil, nil, []byte("hunter2"), nil)
		Expect(secret.ResetEncryptionKey(ctx, db, k, other)).To(Succeed())
		Expect(pending()).To(BeFalse())
		b := MustSucceed(secret.OpenCipher(ctx, db, k, other))
		Expect(b.Open(nil, nil, sealed, nil)).To(Equal([]byte("hunter2")))
	})
	It("Should change nothing on a DB with no data keys", func(ctx SpecContext) {
		Expect(secret.ResetEncryptionKey(ctx, db, k, other)).To(Succeed())
		Expect(pending()).To(BeFalse())
	})
	It("Should replace each data key when the key opens none", func(
		ctx SpecContext,
	) {
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
		MustSucceed(secret.OpenCipher(ctx, db, k, other))
		next := secret.NewEncryptionKey()
		Expect(secret.CheckEncryptionKey(ctx, db, next)).
			To(MatchError(secret.ErrKeyMismatch))
		Expect(secret.ResetEncryptionKey(ctx, db, next, other)).To(Succeed())
		Expect(pending()).To(BeTrue())
		Expect(secret.CheckEncryptionKey(ctx, db, next)).To(Succeed())
		MustSucceed(secret.OpenCipher(ctx, db, next, other))
		Expect(secret.CheckEncryptionKey(ctx, db, k)).
			To(MatchError(secret.ErrKeyMismatch))
	})
	It("Should reset when only one data key does not open", func(ctx SpecContext) {
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
		MustSucceed(secret.OpenCipher(ctx, db, secret.NewEncryptionKey(), other))
		Expect(secret.ResetEncryptionKey(ctx, db, k, other)).To(Succeed())
		Expect(pending()).To(BeTrue())
		MustSucceed(secret.OpenCipher(ctx, db, k, other))
	})
	It("Should keep a reset pending until FinishReset", func(ctx SpecContext) {
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
		next := secret.NewEncryptionKey()
		Expect(secret.ResetEncryptionKey(ctx, db, next)).To(Succeed())
		Expect(secret.CheckEncryptionKey(ctx, db, next)).To(Succeed())
		Expect(secret.ResetEncryptionKey(ctx, db, next)).To(Succeed())
		Expect(pending()).To(BeTrue())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secret.FinishReset(ctx, tx)
		})).To(Succeed())
		Expect(pending()).To(BeFalse())
	})
})

var _ = Describe("AllowReset", func() {
	var (
		db *gorp.DB
		k  secret.EncryptionKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		k = secret.NewEncryptionKey()
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
	It("Should allow nothing before the call", func() {
		Expect(MustSucceed(secret.ResetAllowed(db))).To(BeFalse())
	})
	It("Should start no reset by itself", func(ctx SpecContext) {
		Expect(secret.AllowReset(ctx, db)).To(Succeed())
		Expect(MustSucceed(secret.ResetAllowed(db))).To(BeTrue())
		Expect(MustSucceed(secret.ResetPending(db))).To(BeFalse())
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
	DescribeTable("Should hold for one ResetEncryptionKey",
		func(ctx SpecContext, next func() secret.EncryptionKey, pending bool) {
			Expect(secret.AllowReset(ctx, db)).To(Succeed())
			Expect(secret.ResetEncryptionKey(ctx, db, next())).To(Succeed())
			Expect(MustSucceed(secret.ResetAllowed(db))).To(BeFalse())
			Expect(MustSucceed(secret.ResetPending(db))).To(Equal(pending))
		},
		Entry(
			"with the key that opens the data",
			func() secret.EncryptionKey { return k },
			false,
		),
		Entry("with another key", secret.NewEncryptionKey, true),
	)
})

var _ = Describe("Reset store errors", func() {
	var (
		store *hookkv.DB
		db    *gorp.DB
		k     secret.EncryptionKey
	)
	BeforeEach(func(ctx SpecContext) {
		store = hookkv.New()
		db = DeferClose(gorp.Wrap(store))
		StartRun(db.Run)
		k = secret.NewEncryptionKey()
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
	It("Should return the error of a data key read", func(ctx SpecContext) {
		DeferCleanup(store.FailOp(hookkv.OpGet, []byte("sy_secret_data_key"), errStore))
		Expect(secret.ResetEncryptionKey(ctx, db, secret.NewEncryptionKey())).
			To(MatchError(errStore))
		Expect(MustSucceed(secret.ResetPending(db))).To(BeFalse())
	})
	It("Should leave the data keys when a delete fails", func(ctx SpecContext) {
		DeferCleanup(
			store.FailOp(hookkv.OpDelete, []byte("sy_secret_data_key"), errStore),
		)
		Expect(secret.ResetEncryptionKey(ctx, db, secret.NewEncryptionKey())).
			To(MatchError(errStore))
		Expect(MustSucceed(secret.ResetPending(db))).To(BeFalse())
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
	It("Should keep the permission when the reset fails", func(ctx SpecContext) {
		Expect(secret.AllowReset(ctx, db)).To(Succeed())
		DeferCleanup(
			store.FailOp(hookkv.OpDelete, []byte("sy_secret_data_key"), errStore),
		)
		Expect(secret.ResetEncryptionKey(ctx, db, secret.NewEncryptionKey())).
			To(MatchError(errStore))
		Expect(MustSucceed(secret.ResetAllowed(db))).To(BeTrue())
	})
	DescribeTable("Should return the error of a read",
		func(ctx SpecContext, key string, read func(kv.Reader) (bool, error)) {
			DeferCleanup(store.FailOp(hookkv.OpGet, []byte(key), errStore))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := read(tx)
				return err
			})).To(MatchError(errStore))
		},
		Entry(
			"of a pending reset",
			"sy_secrets_key_reset_pending",
			secret.ResetPending,
		),
		Entry(
			"of an allowed reset",
			"sy_secrets_key_reset_allowed",
			secret.ResetAllowed,
		),
	)
})

var _ = Describe("ClearValues", func() {
	var (
		e      *env
		stored secret.Secret
		file   secret.Secret
	)
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx)
		e.openDevices(ctx)
		stored = e.createStored(ctx, "Broker password", "hunter2")
		file = e.createFile(ctx, "Broker key", "key.pem", coreRack)
		Expect(gorp.NewCreate[string, *device]().
			Entry(&device{Key: "d1", Password: stored.Base().Key}).
			Exec(ctx, e.db)).To(Succeed())
		Expect(e.write(ctx, func(w secret.Writer) error {
			return w.ClearValues(ctx)
		})).To(Succeed())
	})
	It("Should keep each record and the entries that name it", func(
		ctx SpecContext,
	) {
		Expect(e.retrieve(ctx, stored.Base().Key).Base().Name).
			To(Equal("Broker password"))
		Expect(e.retrieve(ctx, file.Base().Key).Variant).
			To(Equal(file.Variant))
		err := e.write(ctx, func(w secret.Writer) error {
			return w.Delete(ctx, stored.Base().Key)
		})
		_, restricted := errors.AsType[gorp.RestrictError](err)
		Expect(restricted).To(BeTrue(), "%v", err)
	})
	It("Should refuse to reveal a cleared value and name the secret", func(
		ctx SpecContext,
	) {
		Expect(e.svc.Reveal(ctx, e.db, stored.Base().Key)).Error().To(MatchError(
			ContainSubstring(`secret "Broker password" has no value`),
		))
	})
	It("Should reveal a value that is set again", func(ctx SpecContext) {
		Expect(e.write(ctx, func(w secret.Writer) error {
			_, err := w.Apply(
				ctx,
				stored.Base().Key,
				secret.NewReplaceValueAction(
					secret.ReplaceValuePayload{Value: "hunter3"},
				),
			)
			return err
		})).To(Succeed())
		Expect(e.svc.Reveal(ctx, e.db, stored.Base().Key)).
			To(HaveKeyWithValue(stored.Base().Key, []byte("hunter3")))
	})
})
