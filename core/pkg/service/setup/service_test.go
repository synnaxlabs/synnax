// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setup_test

import (
	"context"
	"crypto/cipher"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/setup"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/bcrypt"
)

// slowDB is a database whose reads wait while a spec holds reads.
type slowDB struct {
	kv.DB
	reads sync.RWMutex
	// waiting gets a value for each read, before it waits.
	waiting chan struct{}
}

func (d *slowDB) wait() {
	select {
	case d.waiting <- struct{}{}:
	default:
	}
	d.reads.RLock()
	defer d.reads.RUnlock()
}

func (d *slowDB) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	d.wait()
	return d.DB.Get(key, opts...)
}

func (d *slowDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	d.wait()
	return d.DB.OpenIterator(opts)
}

var _ = Describe("ServiceConfig", func() {
	full := func() setup.ServiceConfig {
		return setup.ServiceConfig{
			Password:     &password.Service{},
			Username:     "synnax",
			PasswordFile: "root-password",
			Interval:     time.Minute,
		}
	}

	It("Should take the fields that the other config sets", func() {
		other := full()
		merged := setup.ServiceConfig{
			Password:     &password.Service{},
			Username:     "root",
			PasswordFile: "other",
			Interval:     time.Second,
		}.Override(other)
		Expect(merged.Password).To(BeIdenticalTo(other.Password))
		Expect(merged.Username).To(Equal("synnax"))
		Expect(merged.PasswordFile).To(Equal("root-password"))
		Expect(merged.Interval).To(Equal(time.Minute))
	})

	It("Should need no file without a username", func() {
		Expect(setup.NewService(setup.ServiceConfig{Password: &password.Service{}})).
			ToNot(BeNil())
	})

	DescribeTable("Should fail when a field is missing",
		func(unset func(*setup.ServiceConfig), msg string) {
			cfg := full()
			unset(&cfg)
			Expect(setup.NewService(cfg)).Error().To(MatchError(msg))
		},
		Entry("password", func(c *setup.ServiceConfig) {
			c.Password = nil
		}, "password: must be non-nil"),
		Entry("password file", func(c *setup.ServiceConfig) {
			c.PasswordFile = ""
		}, "password_file: required with a username"),
		Entry("interval", func(c *setup.ServiceConfig) {
			c.Interval = -1
		}, "interval: must be positive"),
	)
})

var _ = Describe("Service", func() {
	const (
		username = "synnax"
		made     = "MADE-BY-THE-CORE"
	)
	var (
		disk      *slowDB
		db        *gorp.DB
		passwords *password.Service
		sealer    cipher.AEAD
		cfg       setup.ServiceConfig
		logs      *observer.ObservedLogs
		// looks counts the calls of looked.
		looks *atomic.Int32
	)
	set := func(ctx SpecContext, subject resource.ID, name, plaintext string) {
		GinkgoHelper()
		hash := MustSucceed(passwords.Hash(plaintext))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return passwords.NewWriter(tx).Set(ctx, subject, name, hash)
		})).To(Succeed())
	}
	subject := func(ctx SpecContext, users *gorp.Table[user.Key, *user.User]) resource.ID {
		GinkgoHelper()
		u := user.User{Key: uuid.New(), Name: "subject"}
		Expect(users.NewCreate().Entry(&u).Exec(ctx, db)).To(Succeed())
		return u.ResourceID()
	}
	var root, other resource.ID
	BeforeEach(func(ctx SpecContext) {
		looks = &atomic.Int32{}
		disk = &slowDB{DB: memkv.New(), waiting: make(chan struct{}, 1)}
		db = DeferClose(gorp.Wrap(disk))
		StartRun(db.Run)
		users := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[user.Key, *user.User]{
			DB:   db,
			Name: string(resource.TypeUser),
		}))
		sealer = secrettestutil.NewCipher()
		passwords = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:              sealer,
			DB:                  db,
			WeakHashes:          new(true),
			MaxConcurrentHashes: 1,
			HashWait:            time.Millisecond,
		}))
		root, other = subject(ctx, users), subject(ctx, users)
		set(ctx, root, username, made)
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		cfg = setup.ServiceConfig{
			Instrumentation: alamos.New("setup", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
			Password:     passwords,
			Username:     username,
			PasswordFile: filepath.Join(GinkgoT().TempDir(), "root-password"),
		}
		Expect(os.WriteFile(cfg.PasswordFile, []byte(made), 0o600)).To(Succeed())
	})

	// watch starts Watch, and returns its reports. The channel closes when Watch
	// returns.
	watch := func(ctx SpecContext) <-chan *installation.Setup {
		GinkgoHelper()
		s := MustSucceed(setup.NewService(cfg))
		reports := make(chan *installation.Setup, 10)
		// The last call of looked can come after the spec, when looks is a new counter.
		counter := looks
		go func() {
			defer GinkgoRecover()
			defer close(reports)
			Expect(s.Watch(
				ctx,
				func(left *installation.Setup) { reports <- left },
				func() { counter.Add(1) },
			)).To(Succeed())
		}()
		return reports
	}
	left := Equal(&installation.Setup{Username: username})

	It("Should report the setup until someone sets another password", func(
		ctx SpecContext,
	) {
		reports := watch(ctx)
		Eventually(reports).Should(Receive(left))
		By("Reporting the same after the change of another password")
		set(ctx, other, "alice", "synnax-password")
		Eventually(reports).Should(Receive(left))
		By("Reporting that nothing is left")
		set(ctx, root, username, "a password of a person")
		Eventually(reports).Should(Receive(BeNil()))
		Eventually(reports).Should(BeClosed())
	})

	It("Should report the shared password until a person keeps it", func(
		ctx SpecContext,
	) {
		cfg.Interval = time.Millisecond
		// The password is too short for a new one, so it is a stored one.
		var stored password.Password
		Expect(passwords.NewRetrieve().Where(password.MatchSubjects(root)).
			Entry(&stored).Exec(ctx, db)).To(Succeed())
		stored.Hash = sealer.Seal(nil, nil, MustSucceed(bcrypt.GenerateFromPassword(
			[]byte(setup.SharedPassword), bcrypt.MinCost,
		)), stored.Key[:])
		Expect(gorp.WrapWriter[password.Key, *password.Password](db).
			Set(ctx, &stored)).To(Succeed())
		Expect(os.WriteFile(cfg.PasswordFile, []byte(setup.SharedPassword), 0o600)).
			To(Succeed())
		reports := watch(ctx)
		Eventually(reports).Should(Receive(Equal(
			&installation.Setup{Username: username, Shared: true},
		)))
		Expect(cfg.PasswordFile).To(BeAnExistingFile())
		Expect(os.Remove(cfg.PasswordFile)).To(Succeed())
		Eventually(reports).Should(Receive(BeNil()))
		Eventually(reports).Should(BeClosed())
	})

	It("Should delete the shared password when the user has another one", func(
		ctx SpecContext,
	) {
		Expect(os.WriteFile(cfg.PasswordFile, []byte(setup.SharedPassword), 0o600)).
			To(Succeed())
		reports := watch(ctx)
		Eventually(reports).Should(Receive(BeNil()))
		Eventually(reports).Should(BeClosed())
		Expect(cfg.PasswordFile).ToNot(BeAnExistingFile())
	})

	It("Should end with its context", func(ctx SpecContext) {
		stopped, stop := context.WithCancel(ctx)
		s := MustSucceed(setup.NewService(cfg))
		done := make(chan error, 1)
		go func() { done <- s.Watch(stopped, func(*installation.Setup) {}, stop) }()
		Eventually(done).Should(Receive(BeNil()))
	})

	DescribeTable(
		"Should report at once that nothing is left",
		func(ctx SpecContext, change func(ctx SpecContext)) {
			change(ctx)
			reports := watch(ctx)
			Eventually(reports).Should(Receive(BeNil()))
			Eventually(reports).Should(BeClosed())
			Expect(logs.Len()).To(BeZero())
		},
		Entry("the password changed, and the file stayed", func(ctx SpecContext) {
			set(ctx, root, username, "a password of a person")
		}),
		Entry("there is no file", func(SpecContext) {
			Expect(os.Remove(cfg.PasswordFile)).To(Succeed())
		}),
		Entry("the file is empty", func(SpecContext) {
			Expect(os.Truncate(cfg.PasswordFile, 0)).To(Succeed())
		}),
		Entry(
			"the username is of no user",
			func(SpecContext) { cfg.Username = "root" },
		),
		Entry("a person cannot set the password", func(SpecContext) {
			cfg.Username = ""
		}),
	)

	It("Should log an error, and check again after the next change", func(
		ctx SpecContext,
	) {
		Expect(os.Remove(cfg.PasswordFile)).To(Succeed())
		Expect(os.Mkdir(cfg.PasswordFile, 0o700)).To(Succeed())
		reports := watch(ctx)
		Eventually(looks.Load).Should(BeEquivalentTo(1))
		By("Reporting nothing, because the last report can still hold")
		Expect(reports).ToNot(Receive())
		Expect(logs.Len()).To(Equal(1))
		Expect(logs.All()[0].Message).
			To(Equal("failed to find if the first setup is left"))
		Expect(os.Remove(cfg.PasswordFile)).To(Succeed())
		Expect(os.WriteFile(cfg.PasswordFile, []byte(made), 0o600)).To(Succeed())
		set(ctx, other, "alice", "synnax-password")
		Eventually(reports).Should(Receive(left))
	})

	It("Should wait while too many logins check a password", func(ctx SpecContext) {
		disk.reads.Lock()
		select {
		case <-disk.waiting:
		default:
		}
		login := make(chan error, 1)
		go func() {
			_, err := passwords.Authenticate(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{
						Username: username,
						Password: "synnax-password",
					},
				},
			})
			login <- err
		}()
		Eventually(disk.waiting).Should(Receive())
		reports := watch(ctx)
		Consistently(reports, 50*time.Millisecond).ShouldNot(Receive())
		disk.reads.Unlock()
		Eventually(login).Should(Receive(MatchError(auth.ErrInvalidCredentials)))
		Eventually(reports).Should(Receive(left))
		Expect(logs.Len()).To(BeZero())
	})
})
