// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package restore_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/restore"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// made holds the keys that a Core gave to one new item of each kind.
type made struct {
	stored, free channel.Key
	rack         rack.Key
}

var _ = Describe("Keys of a restored Core", func() {
	// makeIn makes a channel, a free channel, and a rack called name in l.
	makeIn := func(ctx context.Context, l *service.Layer, db *gorp.DB, name string) made {
		GinkgoHelper()
		stored := channel.Channel{Name: name, DataType: telem.Float32T}
		free := channel.Channel{
			Name:     name + "_free",
			DataType: telem.Float32T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		r := rack.Rack{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := l.Channel.NewWriter(tx)
			if err := w.Create(ctx, &stored); err != nil {
				return err
			}
			if err := w.Create(ctx, &free); err != nil {
				return err
			}
			return l.Rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return made{stored: stored.Key(), free: free.Key(), rack: r.Key}
	}
	// inCore calls f on a start of a Core on dir.
	inCore := func(
		ctx SpecContext,
		dir string,
		f func(l *service.Layer, n testutil.Node),
		cfgs ...service.LayerConfig,
	) {
		GinkgoHelper()
		life := context.WithoutCancel(ctx)
		clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		st := MustSucceed(storage.OpenLayer(life, storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.0.0",
			LogFileSize: storagetestutil.LogFileSize,
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		}))
		stop := StartRun(st.Run)
		n := testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
		clocks.Bind(n.Channel)
		l := MustSucceed(layer.Open(ctx, n, cfgs...))
		f(l, n)
		Expect(l.Close(ctx)).To(Succeed())
		Expect(n.Close()).To(Succeed())
		stop()
		Expect(st.Close(life)).To(Succeed())
	}

	It(
		"Should not be keys that the lost Core gave after its backup",
		SpecTimeout(time.Minute),
		func(ctx SpecContext) {
			tmp := GinkgoT().TempDir()
			backup := filepath.Join(tmp, "backup.tar")
			keyFile := filepath.Join(tmp, "old.key")
			restored := filepath.Join(tmp, "restored")
			// The key of the layer that layer.Open opens.
			Expect(secret.WriteEncryptionKey(keyFile, secret.EncryptionKey{1})).
				To(Succeed())
			var lost made
			inCore(ctx, filepath.Join(tmp, "lost"), func(
				l *service.Layer,
				n testutil.Node,
			) {
				makeIn(ctx, l, n.DB, "before")
				f := MustSucceed(os.Create(filepath.Clean(backup)))
				Expect(n.Storage.WriteBackup(ctx, f)).To(Succeed())
				Expect(f.Close()).To(Succeed())
				lost = makeIn(ctx, l, n.DB, "after")
			})

			cmd := restore.NewCmd()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{
				backup, "--yes", "--secrets-key-file", keyFile, "--data", restored,
			})
			Expect(cmd.Execute()).To(Succeed())

			var next made
			inCore(ctx, restored, func(l *service.Layer, n testutil.Node) {
				next = makeIn(ctx, l, n.DB, "new")
				Expect(next.stored).To(BeNumerically(">", lost.stored))
				Expect(next.free).To(BeNumerically(">", lost.free))
				Expect(next.rack).To(BeNumerically(">", lost.rack))
			})
			inCore(ctx, restored, func(l *service.Layer, n testutil.Node) {
				again := makeIn(ctx, l, n.DB, "again")
				// A start takes a lease of clock keys, and skips no more than that.
				Expect(again.stored).To(BeNumerically("<", next.stored+1<<20))
				Expect(again.free).To(Equal(next.free + 1))
				Expect(again.rack).To(Equal(next.rack + 1))
			})
		},
	)

	Describe("With no key file", func() {
		var (
			restored, token string
			before          user.User
			stored          secret.Secret
			root            = auth.Credentials{
				Username: "root",
				Password: "synnax-password",
			}
		)
		logIn := func(ctx context.Context, l *service.Layer, v auth.ProofVariant) error {
			_, _, err := l.Auth.LogIn(ctx, auth.Proof{Variant: v}, nil)
			return err
		}
		rootOf := func(ctx context.Context, l *service.Layer, db *gorp.DB) user.User {
			GinkgoHelper()
			var u user.User
			Expect(l.User.NewRetrieve().
				Where(user.MatchRootUser(true)).
				Entry(&u).
				Exec(ctx, db)).To(Succeed())
			return u
		}
		BeforeEach(func(ctx SpecContext) {
			tmp := GinkgoT().TempDir()
			backup := filepath.Join(tmp, "backup.tar")
			restored = filepath.Join(tmp, "restored")
			stored = secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: "Key of a link"},
			}}
			inCore(ctx, filepath.Join(tmp, "lost"), func(
				l *service.Layer,
				n testutil.Node,
			) {
				before = rootOf(ctx, l, n.DB)
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
					if _, token, err = l.APIKey.NewWriter(tx).
						Create(ctx, before.ResourceID(), "Driver", apikey.Expiry{}); err != nil {
						return err
					}
					return l.Secret.NewWriter(tx).Create(ctx, &stored, []byte("value"))
				})).To(Succeed())
				f := MustSucceed(os.Create(filepath.Clean(backup)))
				Expect(n.Storage.WriteBackup(ctx, f)).To(Succeed())
				Expect(f.Close()).To(Succeed())
			}, service.LayerConfig{
				SecretsKey:      secret.EncryptionKey{1},
				RootCredentials: root,
			})
			cmd := restore.NewCmd()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{backup, "--yes", "--data", restored})
			Expect(cmd.Execute()).To(Succeed())
		}, NodeTimeout(time.Minute))

		It("Should clear no value when the settings give the key", func(
			ctx SpecContext,
		) {
			inCore(ctx, restored, func(l *service.Layer, n testutil.Node) {
				Expect(logIn(ctx, l, auth.PasswordProof{Credentials: root})).
					To(Succeed())
				Expect(l.Secret.Reveal(ctx, n.DB, stored.Base().Key)).
					To(HaveKeyWithValue(stored.Base().Key, []byte("value")))
			}, service.LayerConfig{
				SecretsKey:      secret.EncryptionKey{1},
				RootCredentials: root,
			})
		}, SpecTimeout(time.Minute))

		It("Should log in with an API key, and keep the secrets and the users", func(
			ctx SpecContext,
		) {
			newRoot := auth.Credentials{Username: "root", Password: "another-password"}
			inCore(ctx, restored, func(l *service.Layer, n testutil.Node) {
				Expect(logIn(ctx, l, auth.APIKeyProof{Key: token})).To(Succeed())
				Expect(logIn(ctx, l, auth.PasswordProof{Credentials: root})).
					To(MatchError(auth.ErrInvalidCredentials))
				Expect(logIn(ctx, l, auth.PasswordProof{Credentials: newRoot})).
					To(Succeed())
				Expect(rootOf(ctx, l, n.DB)).To(Equal(before))
				Expect(l.Secret.Reveal(ctx, n.DB, stored.Base().Key)).Error().
					To(MatchError(ContainSubstring(
						`secret "Key of a link" has no value since the secrets key was reset`,
					)))
			}, service.LayerConfig{
				SecretsKey:      secret.EncryptionKey{2},
				RootCredentials: newRoot,
			})
		}, SpecTimeout(time.Minute))
	})
})
