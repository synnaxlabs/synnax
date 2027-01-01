// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Secrets key reset", func() {
	var (
		n      testutil.Node
		store  *hookkv.DB
		oldKey = secret.EncryptionKey{1}
		newKey = secret.EncryptionKey{2}
		root   = auth.Credentials{Username: "root", Password: "synnax-password"}
		// newRoot is the root password in the start settings of the reset.
		newRoot = auth.Credentials{Username: "root", Password: "another-password"}
		alice   = auth.Credentials{Username: "alice", Password: "their-long-password"}
		// stored is the secret that the broker names.
		stored secret.Secret
		b      broker.Broker
	)
	openLayer := func(
		ctx context.Context,
		key secret.EncryptionKey,
		reset bool,
		creds auth.Credentials,
	) (*service.Layer, error) {
		return layer.Open(ctx, n, service.LayerConfig{
			SecretsKey:             key,
			SecretsKeyResetAllowed: reset,
			RootCredentials:        creds,
		})
	}
	logIn := func(ctx context.Context, l *service.Layer, c auth.Credentials) error {
		_, _, err := l.Auth.LogIn(ctx, auth.Proof{
			Variant: auth.PasswordProof{Credentials: c},
		}, nil)
		return err
	}
	reveal := func(ctx context.Context, l *service.Layer, k secret.Key) error {
		_, err := l.Secret.Reveal(ctx, n.DB, k)
		return err
	}
	passwordOf := func(ctx SpecContext, l *service.Layer, name string) password.Password {
		GinkgoHelper()
		var p password.Password
		Expect(l.Password.NewRetrieve().
			Where(password.MatchUsernames(name)).
			Entry(&p).
			Exec(ctx, n.DB)).To(Succeed())
		return p
	}
	// expectReset expects l to hold the records of the first start, with no value or
	// hash, and the root password of newRoot.
	expectReset := func(ctx SpecContext, l *service.Layer) {
		GinkgoHelper()
		Expect(MustSucceed(secret.ResetPending(n.DB))).To(BeFalse())
		Expect(reveal(ctx, l, stored.Base().Key)).To(MatchError(
			ContainSubstring(`secret "Broker password" has no value`),
		))
		var kept broker.Broker
		Expect(l.MQTT.Brokers.NewRetrieve().
			Where(broker.MatchKeys(b.Key)).
			Entry(&kept).
			Exec(ctx, n.DB)).To(Succeed())
		keptAuth, ok := kept.Auth.Variant.(broker.UsernameAuth)
		Expect(ok).To(BeTrue())
		Expect(keptAuth.Password).To(HaveValue(Equal(stored.Base().Key)))
		err := n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Secret.NewWriter(tx).Delete(ctx, stored.Base().Key)
		})
		_, restricted := errors.AsType[gorp.RestrictError](err)
		Expect(restricted).To(BeTrue(), "%v", err)
		Expect(passwordOf(ctx, l, alice.Username).Hash).To(BeEmpty())
		var u user.User
		Expect(l.User.NewRetrieve().
			Where(user.MatchKeys(MustSucceed(user.KeyFromResourceID(
				passwordOf(ctx, l, alice.Username).Subject,
			)))).
			Entry(&u).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(u.Name).To(Equal(alice.Username))
		Expect(logIn(ctx, l, alice)).To(MatchError(auth.ErrInvalidCredentials))
		Expect(logIn(ctx, l, root)).To(MatchError(auth.ErrInvalidCredentials))
		Expect(logIn(ctx, l, newRoot)).To(Succeed())
	}

	BeforeEach(func(ctx SpecContext) {
		store = DeferClose(hookkv.New())
		clocks := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		st := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			InMemory:    new(true),
			LogFileSize: storagetestutil.LogFileSize,
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		}))
		st.TS.SetRecordedClocks(nil)
		// Run reads the stores, so they change before it starts.
		st.KV, st.Gorp = store, gorp.Wrap(store)
		StartRun(st.Run)
		n = testutil.NewNode(ctx, distribution.LayerConfig{Storage: st})
		clocks.Bind(n.Channel)
		l := MustSucceed(openLayer(ctx, oldKey, false, root))
		var rootUser user.User
		Expect(l.User.NewRetrieve().
			Where(user.MatchRootUser(true)).
			Entry(&rootUser).
			Exec(ctx, n.DB)).To(Succeed())
		h := MustSucceed(l.Password.Hash(ctx, alice.Password))
		rk := rack.Rack{
			Name:         "Plant rack",
			Integrations: []rack.Integration{broker.Integration},
		}
		stored = secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Broker password"},
		}}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			u, err := l.User.NewWriter(tx).Create(ctx, user.User{
				Name: alice.Username,
				Role: rootUser.Role,
			})
			if err != nil {
				return err
			}
			if err = l.Password.NewWriter(tx).
				Set(ctx, u.ResourceID(), alice.Username, h); err != nil {
				return err
			}
			if err = l.Rack.NewWriter(tx).Create(ctx, &rk); err != nil {
				return err
			}
			return l.Secret.NewWriter(tx).Create(ctx, &stored, []byte("hunter2"))
		})).To(Succeed())
		b.SetDefaults()
		b.Rack, b.Name = rk.Key, "Plant broker"
		b.Address = net.Address{Host: "localhost"}
		b.Auth = broker.Auth{Variant: broker.UsernameAuth{
			Username: "plant",
			Password: new(stored.Base().Key),
		}}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.MQTT.Brokers.NewWriter(tx).Create(ctx, &b)
		})).To(Succeed())
		Expect(logIn(ctx, l, alice)).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should refuse a new key without the reset", func(ctx SpecContext) {
		Expect(openLayer(ctx, newKey, false, root)).Error().
			To(MatchError(secret.ErrKeyMismatch))
	})

	It("Should clear the values and hashes that a lost key encrypted", func(
		ctx SpecContext,
	) {
		l := MustSucceed(openLayer(ctx, newKey, true, newRoot))
		expectReset(ctx, l)
		created := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "New password"},
		}}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Secret.NewWriter(tx).Create(ctx, &created, []byte("hunter3"))
		})).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		By("Starting again with the new key and no reset")
		l = MustOpenContext(openLayer(ctx, newKey, false, newRoot))
		Expect(l.Secret.Reveal(ctx, n.DB, created.Base().Key)).
			To(HaveKeyWithValue(created.Base().Key, []byte("hunter3")))
		Expect(logIn(ctx, l, newRoot)).To(Succeed())
	})

	Describe("With no root password in the start settings", func() {
		noPassword := auth.Credentials{Username: root.Username}
		It("Should generate a root password that logs in", func(ctx SpecContext) {
			generated := noPassword
			l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
				SecretsKey:             newKey,
				SecretsKeyResetAllowed: true,
				RootCredentials:        noPassword,
				ReportRootPassword: func(pwd string) error {
					generated.Password = pwd
					return nil
				},
			}))
			Expect(generated.Password).ToNot(BeEmpty())
			Expect(logIn(ctx, l, generated)).To(Succeed())
			Expect(logIn(ctx, l, root)).To(MatchError(auth.ErrInvalidCredentials))
		})

		It("Should generate it for a username in another letter case", func(
			ctx SpecContext,
		) {
			generated := auth.Credentials{Username: "Root"}
			l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
				SecretsKey:             newKey,
				SecretsKeyResetAllowed: true,
				RootCredentials:        generated,
				ReportRootPassword: func(pwd string) error {
					generated.Password = pwd
					return nil
				},
			}))
			Expect(generated.Password).ToNot(BeEmpty())
			Expect(logIn(ctx, l, generated)).To(Succeed())
			var roots []user.User
			Expect(l.User.NewRetrieve().
				Where(user.MatchRootUser(true)).
				Entries(&roots).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(roots).To(HaveLen(1))
			Expect(roots[0].Name).To(Equal(root.Username))
		})

		It("Should generate it on the next start when the reset stopped first", func(
			ctx SpecContext,
		) {
			errReport := errors.New("no terminal")
			Expect(layer.Open(ctx, n, service.LayerConfig{
				SecretsKey:             newKey,
				SecretsKeyResetAllowed: true,
				RootCredentials:        noPassword,
				ReportRootPassword:     func(string) error { return errReport },
			})).Error().To(MatchError(errReport))
			generated := noPassword
			l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
				SecretsKey:      newKey,
				RootCredentials: noPassword,
				ReportRootPassword: func(pwd string) error {
					generated.Password = pwd
					return nil
				},
			}))
			Expect(logIn(ctx, l, generated)).To(Succeed())
		})
	})

	It("Should finish a reset that stopped before it cleared", func(
		ctx SpecContext,
	) {
		Expect(secret.ResetEncryptionKey(
			ctx,
			n.DB,
			newKey,
			"sy_password_data_key",
		)).To(Succeed())
		Expect(secret.CheckEncryptionKey(ctx, n.DB, newKey)).To(Succeed())
		MustSucceed(secret.OpenCipher(ctx, n.DB, newKey, "sy_password_data_key"))
		l := MustOpenContext(openLayer(ctx, newKey, true, newRoot))
		expectReset(ctx, l)
	})

	Describe("After a restore allowed it", func() {
		BeforeEach(func(ctx SpecContext) {
			Expect(secret.AllowReset(ctx, n.DB)).To(Succeed())
		})

		It("Should reset on one start with a new key, and on no later one", func(
			ctx SpecContext,
		) {
			l := MustSucceed(openLayer(ctx, newKey, false, newRoot))
			expectReset(ctx, l)
			Expect(MustSucceed(secret.ResetAllowed(n.DB))).To(BeFalse())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(openLayer(ctx, secret.EncryptionKey{3}, false, newRoot)).Error().
				To(MatchError(secret.ErrKeyMismatch))
		})

		It("Should clear nothing with the key that opens the data", func(
			ctx SpecContext,
		) {
			core, logs := observer.New(zap.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			l := MustSucceed(layer.Open(ctx, n, service.LayerConfig{
				SecretsKey:      oldKey,
				RootCredentials: root,
				Instrumentation: alamos.New("layer", alamos.WithLogger(logger)),
			}))
			Expect(logs.FilterMessageSnippet("secrets key").Len()).To(BeZero())
			Expect(MustSucceed(secret.ResetAllowed(n.DB))).To(BeFalse())
			Expect(reveal(ctx, l, stored.Base().Key)).To(Succeed())
			Expect(logIn(ctx, l, alice)).To(Succeed())
			Expect(logIn(ctx, l, root)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(openLayer(ctx, newKey, false, root)).Error().
				To(MatchError(secret.ErrKeyMismatch))
		})

		DescribeTable("Should finish on the next start when a start stops",
			func(ctx SpecContext, op hookkv.Op, key string) {
				errStore := errors.New("disk failure")
				remove := store.FailOp(op, []byte(key), errStore)
				Expect(openLayer(ctx, newKey, false, newRoot)).Error().
					To(MatchError(errStore))
				remove()
				l := MustOpenContext(openLayer(ctx, newKey, false, newRoot))
				expectReset(ctx, l)
				Expect(MustSucceed(secret.ResetAllowed(n.DB))).To(BeFalse())
			},
			Entry(
				"before the reset is pending",
				hookkv.OpSet,
				"sy_secrets_key_reset_pending",
			),
			Entry(
				"before the reset finishes",
				hookkv.OpDelete,
				"sy_secrets_key_reset_pending",
			),
		)

		It("Should return the error of a read of the permission", func(
			ctx SpecContext,
		) {
			errStore := errors.New("disk failure")
			DeferCleanup(store.FailOp(
				hookkv.OpGet,
				[]byte("sy_secrets_key_reset_allowed"),
				errStore,
			))
			Expect(openLayer(ctx, newKey, false, root)).Error().
				To(MatchError(errStore))
		})
	})

	DescribeTable("Should finish on the next start when the store fails",
		func(ctx SpecContext, op hookkv.Op, key string) {
			errStore := errors.New("disk failure")
			remove := store.FailOp(op, []byte(key), errStore)
			Expect(openLayer(ctx, newKey, true, newRoot)).Error().
				To(MatchError(errStore))
			remove()
			l := MustOpenContext(openLayer(ctx, newKey, true, newRoot))
			expectReset(ctx, l)
		},
		Entry("before the reset starts", hookkv.OpGet, "sy_password_data_key"),
		Entry(
			"before the reset is pending",
			hookkv.OpSet,
			"sy_secrets_key_reset_pending",
		),
		Entry(
			"when the reset finishes",
			hookkv.OpDelete,
			"sy_secrets_key_reset_pending",
		),
	)

	It("Should reset nothing and warn when the key opens the data", func(
		ctx SpecContext,
	) {
		core, logs := observer.New(zap.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		l := MustOpenContext(layer.Open(ctx, n, service.LayerConfig{
			SecretsKey:             oldKey,
			SecretsKeyResetAllowed: true,
			RootCredentials:        root,
			Instrumentation:        alamos.New("layer", alamos.WithLogger(logger)),
		}))
		Expect(logs.FilterMessageSnippet("Remove --reset-secrets-key").Len()).
			To(Equal(1))
		Expect(l.Secret.Reveal(ctx, n.DB, stored.Base().Key)).
			To(HaveKeyWithValue(stored.Base().Key, []byte("hunter2")))
		Expect(logIn(ctx, l, alice)).To(Succeed())
		Expect(logIn(ctx, l, root)).To(Succeed())
	})
})
