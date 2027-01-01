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
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	v3 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/testutil/memkv"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

func proof(username, pwd string) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: username, Password: pwd},
	}}
}

// changing runs change after a proof checks out, before the login that asked opens its
// session.
type changing struct {
	auth.Authenticator
	change func(context.Context)
}

func (c changing) Authenticate(
	ctx context.Context,
	proof auth.Proof,
) (auth.Identity, error) {
	identity, err := c.Authenticator.Authenticate(ctx, proof)
	if err == nil {
		c.change(ctx)
	}
	return identity, err
}

// changingKeys is a changing authenticator of API keys.
type changingKeys struct {
	changing
	keys *apikey.Service
}

func (c changingKeys) MarkUsed(
	ctx context.Context,
	tx gorp.Tx,
	uses map[uuid.UUID]telem.TimeStamp,
) error {
	return c.keys.MarkUsed(ctx, tx, uses)
}

// unreadable fails each read of a credential version with err, once err is set.
type unreadable struct {
	auth.Authenticator
	err *error
}

func (u unreadable) Version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	if *u.err != nil {
		return 0, *u.err
	}
	return u.Authenticator.Version(ctx, snap, credential)
}

// hookedClock runs hook, when set, on each read of the time.
type hookedClock struct {
	*timetestutil.Clock
	hook *func()
}

func (c hookedClock) Now() time.Time {
	if *c.hook != nil {
		(*c.hook)()
	}
	return c.Clock.Now()
}

func keyProof(token string) auth.Proof {
	return auth.Proof{Variant: auth.APIKeyProof{
		APIKeyCredentials: auth.APIKeyCredentials{Key: token},
	}}
}

var _ = Describe("ServiceConfig", func() {
	var (
		cfg   auth.ServiceConfig
		auths auth.Authenticators
	)
	BeforeEach(func(ctx SpecContext) {
		pw := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     secrettestutil.NewCipher(),
			DB:         db,
			WeakHashes: new(true),
		}))
		auths = auth.Authenticators{Password: pw}
		cfg = auth.ServiceConfig{
			DB:                db,
			Authenticators:    auths,
			IdleTimeout:       time.Hour,
			Clock:             xtime.Real,
			HoldCheckInterval: time.Second,
			Disabled: func(context.Context, gorp.Tx, resource.ID) (bool, error) {
				return true, nil
			},
		}
	})
	Describe("Override", func() {
		It("Should take each field from the override when the base is zero", func(
			ctx SpecContext,
		) {
			result := auth.ServiceConfig{}.Override(cfg)
			Expect(result.DB).To(Equal(db))
			Expect(result.Authenticators).To(Equal(auths))
			Expect(result.IdleTimeout).To(Equal(time.Hour))
			Expect(result.Clock).To(Equal(xtime.Real))
			Expect(result.HoldCheckInterval).To(Equal(time.Second))
			Expect(result.Disabled(ctx, nil, resource.ID{})).To(BeTrue())
		})
		It("Should keep each field from the base when the override is zero", func(
			ctx SpecContext,
		) {
			result := cfg.Override(auth.ServiceConfig{})
			Expect(result.DB).To(Equal(db))
			Expect(result.Authenticators).To(Equal(auths))
			Expect(result.IdleTimeout).To(Equal(time.Hour))
			Expect(result.Clock).To(Equal(xtime.Real))
			Expect(result.HoldCheckInterval).To(Equal(time.Second))
			Expect(result.Disabled(ctx, nil, resource.ID{})).To(BeTrue())
		})
	})
	Describe("Validate", func() {
		It("Should succeed when every required field is set", func() {
			Expect(cfg.Validate()).To(Succeed())
		})
		DescribeTable(
			"Should return an error when a field is invalid",
			func(mutate func(*auth.ServiceConfig), errorMsg string) {
				mutate(&cfg)
				Expect(cfg.Validate()).To(MatchError(ContainSubstring(errorMsg)))
			},
			Entry(
				"db",
				func(c *auth.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"authenticators",
				func(c *auth.ServiceConfig) { c.Authenticators = auth.Authenticators{} },
				"authenticators: must not be empty",
			),
			Entry(
				"idle timeout",
				func(c *auth.ServiceConfig) { c.IdleTimeout = 0 },
				"idle_timeout",
			),
			Entry("clock", func(c *auth.ServiceConfig) { c.Clock = nil }, "clock"),
			Entry(
				"hold check interval",
				func(c *auth.ServiceConfig) { c.HoldCheckInterval = 0 },
				"hold_check_interval",
			),
		)
	})
})

var _ = Describe("Service", func() {
	const idle = time.Hour
	var (
		svc            *auth.Service
		authenticators auth.Authenticators
		pw             *password.Service
		clock          *timetestutil.Clock
		// onNow runs when the Service next reads the time.
		onNow       func()
		idleTimeout time.Duration
		holdCheck   time.Duration
		alice       resource.ID
		username    string
		// disabled are the subjects that cannot log in, and disabledErr fails the
		// check.
		disabled    set.Set[resource.ID]
		disabledErr error
	)
	logIn := func(ctx SpecContext) (auth.Session, string) {
		GinkgoHelper()
		return MustSucceed2(svc.LogIn(ctx, proof(username, "synnax-password"), nil))
	}
	endSessions := func(ctx context.Context, keys ...auth.SessionKey) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, keys...)
		})
	}
	BeforeEach(func(ctx SpecContext) {
		pw = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     secrettestutil.NewCipher(),
			DB:         db,
			WeakHashes: new(true),
		}))
		clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
		onNow = nil
		idleTimeout = idle
		holdCheck = 30 * time.Second
		authenticators = auth.Authenticators{Password: pw}
		alice = subject()
		username = uuid.New().String()
		disabled, disabledErr = set.New[resource.ID](), nil
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return pw.NewWriter(tx).
				Set(ctx, alice, username, hash(ctx, pw, "synnax-password"))
		})).To(Succeed())
	})
	JustBeforeEach(func(ctx SpecContext) {
		svc = MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB:                db,
			Authenticators:    authenticators,
			IdleTimeout:       idleTimeout,
			HoldCheckInterval: holdCheck,
			Clock:             hookedClock{Clock: clock, hook: &onNow},
			Disabled: func(_ context.Context, _ gorp.Tx, s resource.ID) (bool, error) {
				return disabled.Contains(s), disabledErr
			},
		}))
	})
	Describe("OpenService", func() {
		It("Should return an error when the config is invalid", func(ctx SpecContext) {
			Expect(auth.OpenService(ctx, auth.ServiceConfig{})).Error().
				To(MatchError(ContainSubstring("db: must be non-nil")))
		})
		Describe("With a session that an earlier release stored", func() {
			var (
				stored v3.Session
				token  string
			)
			BeforeEach(func(ctx SpecContext) {
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:         db,
					Namespace:  "Session",
					Migrations: []gorp.Migration{v3.NewMigration(pw.Version)},
				})).To(Succeed())
				var p password.Password
				Expect(pw.NewRetrieve().Where(password.MatchSubjects(alice)).Entry(&p).
					Exec(ctx, db)).To(Succeed())
				stored = v3.Session{
					Key:               uuid.New(),
					Subject:           alice,
					Credential:        p.Key,
					CredentialVersion: MustSucceed(pw.Version(ctx, db, p.Key)),
					LastActive:        telem.NewTimeStamp(clock.Now()),
				}
				token, _ = MustSucceed2(auth.NewToken("sys_", stored.Key))
				_, secret := MustSucceed2(auth.ParseToken("sys_", token))
				sum := sha256.Sum256(secret)
				stored.Hash = sum[:]
				Expect(gorp.WrapWriter[v3.SessionKey, *v3.Session](db).
					Set(ctx, &stored)).To(Succeed())
			})
			It("Should accept its token as a full session", func(ctx SpecContext) {
				session := MustSucceed(svc.Authenticate(ctx, token))
				Expect(session.Key).To(Equal(stored.Key))
				Expect(session.Subject).To(Equal(alice))
				Expect(session.Scope).To(BeNil())
			})
		})
	})
	Describe("LogIn", func() {
		It(
			"Should open a session for the identity the proof proves",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				Expect(token).To(HavePrefix("sys_"))
				Expect(session.Subject).To(Equal(alice))
				var stored auth.Session
				Expect(
					svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).Entry(&stored).
						Exec(ctx, db),
				).To(Succeed())
				Expect(stored).To(Equal(session))
				var p password.Password
				Expect(pw.NewRetrieve().Where(password.MatchSubjects(alice)).Entry(&p).
					Exec(ctx, db)).To(Succeed())
				Expect(session.Credential).To(Equal(p.Key))
			},
		)
		It("Should store the token's hash, never the token", func(ctx SpecContext) {
			session, token := logIn(ctx)
			var stored auth.Session
			Expect(
				svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).Entry(&stored).
					Exec(ctx, db),
			).To(Succeed())
			Expect(stored.Hash).To(HaveLen(49))
			Expect(stored.Hash).To(Equal(session.Hash))
			Expect(string(stored.Hash)).ToNot(ContainSubstring(token))
		})
		It("Should return the authenticator's error", func(ctx SpecContext) {
			Expect(svc.LogIn(ctx, proof(username, "wrong"), nil)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should refuse a disabled subject after a right proof", func(
			ctx SpecContext,
		) {
			disabled.Add(alice)
			Expect(svc.LogIn(ctx, proof(username, "synnax-password"), nil)).Error().
				To(HaveWireType("sy.auth.user_disabled"))
			Expect(svc.LogIn(ctx, proof(username, "wrong"), nil)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(svc.NewRetrieve().Where(auth.MatchSubjects(alice)).
				Exists(ctx, db)).To(BeFalse())
		})
		It("Should return the error of the disabled check", func(ctx SpecContext) {
			disabledErr = errors.New("check failed")
			Expect(svc.LogIn(ctx, proof(username, "synnax-password"), nil)).Error().
				To(MatchError(disabledErr))
		})
		It("Should reject a proof with no method", func(ctx SpecContext) {
			Expect(svc.LogIn(ctx, auth.Proof{}, nil)).Error().
				To(MatchError(validate.ErrValidation))
		})
		Describe("With no authenticator for the method", func() {
			BeforeEach(func(ctx SpecContext) {
				authenticators = auth.Authenticators{
					APIKey: MustOpen(
						apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}),
					),
				}
			})
			It("Should reject the proof", func(ctx SpecContext) {
				Expect(svc.LogIn(ctx, proof(username, "synnax-password"), nil)).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("not accepted")),
					))
			})
		})
	})
	Describe("Scope", func() {
		scope := &auth.Scope{
			Name: "Alice, through Core B",
			Permissions: []auth.Permission{{
				Types:   []resource.Type{resource.TypeChannel},
				Actions: []access.Action{access.ActionRetrieve},
			}},
		}
		// authenticated returns the scope of the session that token belongs to.
		authenticated := func(ctx SpecContext, token string) *auth.Scope {
			GinkgoHelper()
			return MustSucceed(svc.Authenticate(ctx, token)).Scope
		}
		storedScope := func(ctx SpecContext, key auth.SessionKey) *auth.Scope {
			GinkgoHelper()
			var stored auth.Session
			Expect(svc.NewRetrieve().Where(auth.MatchKeys(key)).Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			return stored.Scope
		}
		narrowed := func(ctx SpecContext) (auth.Session, string) {
			GinkgoHelper()
			return MustSucceed2(
				svc.LogIn(ctx, proof(username, "synnax-password"), scope),
			)
		}

		It("Should narrow the session of a login", func(ctx SpecContext) {
			session, token := narrowed(ctx)
			Expect(session.Scope).To(Equal(scope))
			Expect(storedScope(ctx, session.Key)).To(Equal(scope))
			Expect(authenticated(ctx, token)).To(Equal(scope))
		})
		It("Should open a full session with no scope", func(ctx SpecContext) {
			session, token := logIn(ctx)
			Expect(session.Scope).To(BeNil())
			Expect(authenticated(ctx, token)).To(BeNil())
		})
		DescribeTable("Should refuse an invalid scope and open no session",
			func(ctx SpecContext, scope auth.Scope, message string) {
				Expect(
					svc.LogIn(ctx, proof(username, "synnax-password"), &scope),
				).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("scope."+message)),
					))
				Expect(svc.NewRetrieve().Where(auth.MatchSubjects(alice)).
					Exists(ctx, db)).To(BeFalse())
			},
			Entry("no name", auth.Scope{}, "name: required"),
			Entry(
				"a name that is too long",
				auth.Scope{Name: strings.Repeat("a", 257)},
				"name: must be",
			),
			Entry(
				"too many permissions",
				auth.Scope{Name: "B", Permissions: make([]auth.Permission, 1025)},
				"permissions: must hold at most 1024",
			),
			Entry(
				"too many types",
				auth.Scope{Name: "B", Permissions: []auth.Permission{
					{Types: make([]resource.Type, 512)},
					{Types: make([]resource.Type, 511)},
				}},
				"permissions: must hold at most 1024",
			),
			Entry(
				"too many actions",
				auth.Scope{Name: "B", Permissions: []auth.Permission{
					{Actions: make([]access.Action, 1024)},
				}},
				"permissions: must hold at most 1024",
			),
		)
		It("Should narrow a session that the Writer opens", func(ctx SpecContext) {
			old, _ := logIn(ctx)
			var token string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				_, token, err = svc.NewWriter(tx).
					Open(ctx, alice, old.Credential, scope)
				return err
			})).To(Succeed())
			Expect(authenticated(ctx, token)).To(Equal(scope))
		})
		It("Should refuse an invalid scope that the Writer opens", func(
			ctx SpecContext,
		) {
			old, _ := logIn(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx).
					Open(ctx, alice, old.Credential, &auth.Scope{})
				return err
			})).To(MatchError(validate.ErrValidation))
		})
		DescribeTable("Should keep the scope when the session is stored again",
			func(ctx SpecContext, store func(SpecContext, auth.Session, string)) {
				session, token := narrowed(ctx)
				store(ctx, session, token)
				Expect(storedScope(ctx, session.Key)).To(Equal(scope))
				Expect(authenticated(ctx, token)).To(Equal(scope))
			},
			Entry("with its last use", func(
				ctx SpecContext,
				session auth.Session,
				token string,
			) {
				clock.Advance(idle / 2)
				MustSucceed(svc.Authenticate(ctx, token))
				var stored auth.Session
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Entry(&stored).Exec(ctx, db)).To(Succeed())
				Expect(stored.LastActive).To(Equal(telem.NewTimeStamp(clock.Now())))
			}),
			Entry("by a sweep while it is held", func(
				ctx SpecContext,
				session auth.Session,
				_ string,
			) {
				_, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				clock.Advance(idle / 2)
				Expect(svc.Sweep(ctx)).To(Succeed())
			}),
			Entry("with the hash of this release", func(
				ctx SpecContext,
				session auth.Session,
				token string,
			) {
				_, secret := MustSucceed2(auth.ParseToken("sys_", token))
				sum := sha256.Sum256(secret)
				session.Hash = sum[:]
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Set(ctx, &session)).To(Succeed())
				Expect(MustSucceed(svc.Authenticate(ctx, token)).Hash).
					To(Equal(auth.HashSecret(secret)))
			}),
			Entry("at a new version of its credential", func(
				ctx SpecContext,
				session auth.Session,
				_ string,
			) {
				changed := hash(ctx, pw, "changed-password")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := pw.NewWriter(tx).
						SetHash(ctx, alice, changed); err != nil {
						return err
					}
					version, err := pw.Version(ctx, tx, session.Credential)
					if err != nil {
						return err
					}
					return svc.NewWriter(tx).
						SetCredentialVersion(ctx, session.Credential, version)
				})).To(Succeed())
			}),
		)
	})
	Describe("WithSubject", func() {
		It("Should accept a login and a token of the subject", func(ctx SpecContext) {
			only := auth.WithSubject(ctx, alice)
			session, token := MustSucceed2(
				svc.LogIn(only, proof(username, "synnax-password"), nil),
			)
			Expect(session.Subject).To(Equal(alice))
			Expect(svc.Authenticate(only, token)).To(Equal(session))
		})
		It("Should refuse a login of someone else", func(ctx SpecContext) {
			session, token, err := svc.LogIn(
				auth.WithSubject(
					ctx,
					subject(),
				),
				proof(username, "synnax-password"),
				nil,
			)
			Expect(err).To(MatchError(auth.ErrInvalidCredentials))
			Expect(session).To(BeZero())
			Expect(token).To(BeEmpty())
			By("Saying the same as to a wrong password")
			Expect(svc.LogIn(ctx, proof(username, "wrong"), nil)).Error().
				To(MatchError(err.Error()))
			Expect(svc.NewRetrieve().Where(auth.MatchSubjects(alice)).
				Exists(ctx, db)).To(BeFalse())
		})
		It("Should refuse to open a session of someone else", func(ctx SpecContext) {
			session, _ := logIn(ctx)
			other := subject()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx).Open(
					auth.WithSubject(ctx, other), alice, session.Credential, nil,
				)
				return err
			})).To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should refuse a token of someone else and keep its session",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				Expect(svc.Authenticate(auth.WithSubject(ctx, subject()), token)).
					Error().To(SatisfyAll(
					MatchError(auth.ErrInvalidToken),
					MatchError(auth.ErrInvalidToken.Error()),
				))
				Expect(svc.Authenticate(ctx, token)).To(Equal(session))
			})
	})
	Describe("The last use of an API key", func() {
		var (
			keys  *apikey.Service
			key   apikey.APIKey
			token string
		)
		BeforeEach(func(ctx SpecContext) {
			keys = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
				DB:    db,
				Clock: clock,
			}))
			authenticators.APIKey = keys
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				key, token, err = keys.NewWriter(tx).
					Create(ctx, alice, "ci", apikey.Expiry{})
				return err
			})).To(Succeed())
		})
		lastUsed := func(ctx SpecContext) *telem.TimeStamp {
			GinkgoHelper()
			var k apikey.APIKey
			Expect(keys.NewRetrieve().Where(apikey.MatchKeys(key.Key)).Entry(&k).
				Exec(ctx, db)).To(Succeed())
			return k.LastUsed
		}
		now := func() telem.TimeStamp { return telem.NewTimeStamp(clock.Now()) }
		It("Should be the login of the key", func(ctx SpecContext) {
			clock.Advance(time.Minute)
			MustSucceed2(svc.LogIn(ctx, keyProof(token), nil))
			Expect(lastUsed(ctx)).To(HaveValue(Equal(now())))
		})
		It("Should not change for a second login in the hour", func(ctx SpecContext) {
			first := now()
			MustSucceed2(svc.LogIn(ctx, keyProof(token), nil))
			clock.Advance(time.Minute)
			MustSucceed2(svc.LogIn(ctx, keyProof(token), nil))
			Expect(lastUsed(ctx)).To(HaveValue(Equal(first)))
		})
		It("Should not change for a login that fails", func(ctx SpecContext) {
			wrong, _ := MustSucceed2(auth.NewToken("syk_", key.Key))
			Expect(svc.LogIn(ctx, keyProof(wrong), nil)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(lastUsed(ctx)).To(BeNil())
		})
		It("Should not change for a login with a password", func(ctx SpecContext) {
			logIn(ctx)
			Expect(lastUsed(ctx)).To(BeNil())
		})
		It("Should follow a session that a stream holds", func(ctx SpecContext) {
			session, _ := MustSucceed2(svc.LogIn(ctx, keyProof(token), nil))
			_, release := MustSucceed2(svc.Hold(ctx, session.Key))
			defer release()
			clock.Advance(2 * idle)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(lastUsed(ctx)).To(HaveValue(Equal(now())))
		})
	})
	Describe("Methods", func() {
		BeforeEach(func(ctx SpecContext) {
			authenticators.APIKey = MustOpen(
				apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}),
			)
		})
		It("Should list the accepted methods in order", func() {
			Expect(svc.Methods()).To(Equal([]auth.Method{
				auth.MethodAPIKey,
				auth.MethodPassword,
			}))
		})
	})
	Describe("Accepts", func() {
		It("Should accept a method with an authenticator", func() {
			Expect(svc.Accepts(auth.MethodPassword)).To(Succeed())
		})
		It("Should refuse a method with no authenticator", func() {
			Expect(svc.Accepts(auth.MethodAPIKey)).
				To(MatchError(validate.ErrValidation))
		})
	})
	Describe("Authenticate", func() {
		It("Should return the session a token belongs to", func(ctx SpecContext) {
			session, token := logIn(ctx)
			Expect(svc.Authenticate(ctx, token)).To(Equal(session))
		})
		Describe("With a SHA-256 hash from an earlier release", func() {
			var (
				session auth.Session
				token   string
				legacy  []byte
			)
			JustBeforeEach(func(ctx SpecContext) {
				session, token = logIn(ctx)
				_, secret := MustSucceed2(auth.ParseToken("sys_", token))
				sum := sha256.Sum256(secret)
				legacy = sum[:]
				session.Hash = legacy
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Set(ctx, &session)).To(Succeed())
			})
			storedHash := func(ctx SpecContext) []byte {
				GinkgoHelper()
				var stored auth.Session
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Entry(&stored).Exec(ctx, db)).To(Succeed())
				return stored.Hash
			}
			It(
				"Should accept the token and store its SHA-384 hash",
				func(ctx SpecContext) {
					_, secret := MustSucceed2(auth.ParseToken("sys_", token))
					got := MustSucceed(svc.Authenticate(ctx, token))
					Expect(got.Hash).To(Equal(auth.HashSecret(secret)))
					Expect(storedHash(ctx)).To(Equal(auth.HashSecret(secret)))
					Expect(svc.Authenticate(ctx, token)).To(Equal(got))
				},
			)
			It("Should reject a wrong secret and keep the hash", func(ctx SpecContext) {
				raw := MustSucceed(base64.RawURLEncoding.DecodeString(token[4:]))
				raw[len(raw)-1] ^= 1
				wrong := "sys_" + base64.RawURLEncoding.EncodeToString(raw)
				Expect(svc.Authenticate(ctx, wrong)).Error().
					To(MatchError(auth.ErrInvalidToken))
				Expect(storedHash(ctx)).To(Equal(legacy))
			})
			It(
				"Should reject the token of a session that ends before its new hash",
				func(
					ctx SpecContext,
				) {
					// Authenticate reads the time after its read and before the new
					// hash.
					// The clock read of the service calls this, so the offset keeps
					// a failure on this line.
					onNow = func() {
						onNow = nil
						ExpectWithOffset(0, endSessions(ctx, session.Key)).To(Succeed())
					}
					Expect(svc.Authenticate(ctx, token)).Error().
						To(MatchError(auth.ErrInvalidToken))
					Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
						Exists(ctx, db)).To(BeFalse())
				},
			)
		})
		It("Should end a session whose method is turned off", func(ctx SpecContext) {
			other := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(other.Run)
			otherUsers := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[user.Key, *user.User]{
					DB:   other,
					Name: string(resource.TypeUser),
				},
			))
			u := user.User{Key: uuid.New(), Name: "subject"}
			Expect(otherUsers.NewCreate().Entry(&u).Exec(ctx, other)).To(Succeed())
			otherPw := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				Cipher:     secrettestutil.NewCipher(),
				DB:         other,
				WeakHashes: new(true),
			}))
			Expect(other.WithTx(ctx, func(tx gorp.Tx) error {
				return otherPw.NewWriter(tx).
					Set(
						ctx,
						u.ResourceID(),
						username,
						hash(ctx, otherPw, "synnax-password"),
					)
			})).To(Succeed())
			on := MustSucceed(auth.OpenService(ctx, auth.ServiceConfig{
				DB: other,
				Authenticators: auth.Authenticators{
					Password: otherPw,
				},
			}))
			session, token := MustSucceed2(
				on.LogIn(ctx, proof(username, "synnax-password"), nil),
			)
			Expect(on.Close()).To(Succeed())
			off := MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
				DB: other,
				Authenticators: auth.Authenticators{
					APIKey: MustOpen(apikey.OpenService(
						ctx,
						apikey.ServiceConfig{DB: other},
					)),
				},
			}))
			Expect(off.Authenticate(ctx, token)).Error().
				To(MatchError(auth.ErrInvalidToken))
			Expect(off.NewRetrieve().
				Where(auth.MatchKeys(session.Key)).
				Exec(ctx, other)).To(MatchError(query.ErrNotFound))
		})
		DescribeTable(
			"Should reject a token that matches no session",
			func(ctx SpecContext, mangle func(string) string) {
				_, token := logIn(ctx)
				Expect(svc.Authenticate(ctx, mangle(token))).Error().
					To(MatchError(auth.ErrInvalidToken))
			},
			Entry("empty", func(string) string { return "" }),
			Entry(
				"no prefix",
				func(t string) string { return t[len("sys_"):] },
			),
			Entry("not base64", func(t string) string { return t + "!" }),
			Entry("too short", func(t string) string { return t[:len(t)-8] }),
			Entry("wrong secret", func(t string) string {
				b := []byte(t)
				last := len(b) - 1
				if b[last] == 'A' {
					b[last] = 'B'
				} else {
					b[last] = 'A'
				}
				return string(b)
			}),
		)
		Describe("With a credential that changes during its login", func() {
			var (
				keys     *apikey.Service
				keyToken string
				key      apikey.Key
				race     func(context.Context)
			)
			BeforeEach(func(ctx SpecContext) {
				keys = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
					DB:    db,
					Clock: clock,
				}))
				expiry := apikey.Expiry{
					Variant: apikey.LifetimeExpiry{Value: telem.TimeSpan(idle)},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					k, token, err := keys.NewWriter(tx).
						Create(ctx, alice, "ci", expiry)
					key, keyToken = k.Key, token
					return err
				})).To(Succeed())
				race = nil
				hook := func(ctx context.Context) { race(ctx) }
				authenticators = auth.Authenticators{
					Password: changing{Authenticator: pw, change: hook},
					APIKey: changingKeys{
						changing: changing{Authenticator: keys, change: hook},
						keys:     keys,
					},
				}
			})
			inTx := func(ctx context.Context, f func(gorp.Tx) error) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, f)).To(Succeed())
			}
			DescribeTable(
				"Should open no session",
				func(ctx SpecContext, change func(context.Context) auth.Proof) {
					p := change(ctx)
					Expect(svc.LogIn(ctx, p, nil)).Error().
						To(MatchError(auth.ErrInvalidCredentials))
					Expect(svc.NewRetrieve().Where(auth.MatchSubjects(alice)).
						Exists(ctx, db)).To(BeFalse())
				},
				Entry("when the password changes", func(context.Context) auth.Proof {
					race = func(ctx context.Context) {
						changed := hash(ctx, pw, "changed-password")
						inTx(ctx, func(tx gorp.Tx) error {
							return pw.NewWriter(tx).SetHash(ctx, alice, changed)
						})
					}
					return proof(username, "synnax-password")
				}),
				Entry("when the API key is deleted", func(context.Context) auth.Proof {
					race = func(ctx context.Context) {
						inTx(ctx, func(tx gorp.Tx) error {
							return keys.NewWriter(tx).Delete(ctx, key)
						})
					}
					return keyProof(keyToken)
				}),
				Entry("when the API key rotates", func(context.Context) auth.Proof {
					// in the clock tick that created the key
					race = func(ctx context.Context) {
						inTx(ctx, func(tx gorp.Tx) error {
							_, _, err := keys.NewWriter(tx).Rotate(ctx, key, keyToken)
							return err
						})
					}
					return keyProof(keyToken)
				}),
				Entry("when the API key expires", func(context.Context) auth.Proof {
					race = func(context.Context) { clock.Advance(idle) }
					return keyProof(keyToken)
				}),
			)
		})
		It(
			"Should reject a session written back after its password changed",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				changed := hash(ctx, pw, "changed-password")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := pw.NewWriter(tx).SetHash(
						ctx,
						alice,
						changed,
					); err != nil {
						return err
					}
					return svc.NewWriter(tx).
						RevokeCredential(ctx, auth.EndReasonRevoked, session.Credential)
				})).To(Succeed())
				// as an activity write that read the session before the change does
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Set(ctx, &session)).To(Succeed())
				Expect(svc.Authenticate(ctx, token)).Error().
					To(HaveWireType("sy.auth.invalid_token.password_changed"))
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Exists(ctx, db)).To(BeFalse())
				By("Telling the other holders of the token too")
				Expect(svc.Authenticate(ctx, token)).Error().
					To(HaveWireType("sy.auth.invalid_token.password_changed"))
			},
		)
		It(
			"Should reject the token of a session that was logged out",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				Expect(endSessions(ctx, session.Key)).To(Succeed())
				Expect(
					svc.Authenticate(ctx, token),
				).Error().
					To(MatchError(auth.ErrInvalidToken))
			},
		)
		It("Should end a session idle past the timeout", func(ctx SpecContext) {
			session, token := logIn(ctx)
			clock.Advance(idle + time.Second)
			Expect(
				svc.Authenticate(ctx, token),
			).Error().
				To(MatchError(auth.ErrExpiredToken))
			Expect(
				svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).Exists(ctx, db),
			).
				To(BeFalse())
		})
		It(
			"Should record activity once the stored mark is a quarter period old",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				clock.Advance(idle / 8)
				Expect(MustSucceed(svc.Authenticate(ctx, token)).LastActive).
					To(Equal(session.LastActive))
				clock.Advance(idle / 4)
				touched := MustSucceed(svc.Authenticate(ctx, token))
				Expect(touched.LastActive).To(BeNumerically(">", session.LastActive))
				var stored auth.Session
				Expect(
					svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).Entry(&stored).
						Exec(ctx, db),
				).To(Succeed())
				Expect(stored.LastActive).To(Equal(touched.LastActive))
			},
		)
		It(
			"Should not restore a session that ends before its activity write",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				clock.Advance(idle / 2)
				// Authenticate reads the time after its read and before its write.
				// The clock read of the service calls this, so the offset keeps a
				// failure on this line.
				onNow = func() {
					onNow = nil
					ExpectWithOffset(0, endSessions(ctx, session.Key)).To(Succeed())
				}
				MustSucceed(svc.Authenticate(ctx, token))
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Exists(ctx, db)).To(BeFalse())
			},
		)
		It(
			"Should count a request made before the stored mark moved",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				clock.Advance(idle/4 - time.Minute)
				MustSucceed(svc.Authenticate(ctx, token))
				clock.Advance(idle*3/4 + 2*time.Minute)
				MustSucceed(svc.Authenticate(ctx, token))
				clock.Advance(idle/4 - time.Minute)
				MustSucceed(svc.Authenticate(ctx, token))
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(
					svc.NewRetrieve().
						Where(auth.MatchKeys(session.Key)).
						Exists(ctx, db),
				).To(BeTrue())
			},
		)
		It(
			"Should keep an active session alive past the timeout",
			func(ctx SpecContext) {
				_, token := logIn(ctx)
				for range 5 {
					clock.Advance(idle / 2)
					MustSucceed(svc.Authenticate(ctx, token))
				}
			},
		)
	})
	It("Should return the configured idle timeout", func() {
		Expect(svc.IdleTimeout()).To(Equal(idle))
	})
	Describe("An ended session", func() {
		revoke := func(
			ctx context.Context,
			reason auth.EndReason,
			keys ...auth.SessionKey,
		) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Revoke(ctx, reason, keys...)
			})).To(Succeed())
		}
		DescribeTable("Should tell the holder of its token why it ended",
			func(ctx SpecContext, reason auth.EndReason, expected, other string) {
				session, token := logIn(ctx)
				revoke(ctx, reason, session.Key)
				for range 2 {
					Expect(svc.Authenticate(ctx, token)).Error().To(SatisfyAll(
						HaveWireType(expected),
						Not(HaveWireType(other)),
						MatchError(auth.ErrInvalidToken),
					))
				}
			},
			Entry(
				"revoked",
				auth.EndReasonRevoked,
				"sy.auth.invalid_token.session_revoked",
				"sy.auth.invalid_token.password_changed",
			),
			Entry(
				"password changed",
				auth.EndReasonPasswordChanged,
				"sy.auth.invalid_token.password_changed",
				"sy.auth.invalid_token.session_revoked",
			),
		)
		It("Should fail on a reason that it does not know", func(ctx SpecContext) {
			session, token := logIn(ctx)
			revoke(ctx, auth.EndReason("other"), session.Key)
			Expect(svc.Authenticate(ctx, token)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(`unknown reason "other"`)),
				Not(MatchError(auth.ErrInvalidToken)),
			))
		})
		It("Should give no reason for a logout", func(ctx SpecContext) {
			session, token := logIn(ctx)
			Expect(endSessions(ctx, session.Key)).To(Succeed())
			Expect(svc.Authenticate(ctx, token)).Error().To(SatisfyAll(
				MatchError(auth.ErrInvalidToken),
				Not(HaveWireType("sy.auth.invalid_token.session_revoked")),
			))
		})
		It("Should give no reason to a caller without the secret", func(
			ctx SpecContext,
		) {
			session, _ := logIn(ctx)
			revoke(ctx, auth.EndReasonRevoked, session.Key)
			forged, _ := MustSucceed2(auth.NewToken("sys_", session.Key))
			Expect(svc.Authenticate(ctx, forged)).Error().To(SatisfyAll(
				MatchError(auth.ErrInvalidToken),
				Not(HaveWireType("sy.auth.invalid_token.session_revoked")),
			))
		})
		It("Should keep the reason across a restart", func(ctx SpecContext) {
			session, token := logIn(ctx)
			revoke(ctx, auth.EndReasonRevoked, session.Key)
			Expect(svc.Close()).To(Succeed())
			restarted := MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
				DB:             db,
				Authenticators: authenticators,
				IdleTimeout:    idleTimeout,
				Clock:          clock,
			}))
			Expect(restarted.Authenticate(ctx, token)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
		})
		It("Should forget the reason after the idle timeout", func(ctx SpecContext) {
			session, token := logIn(ctx)
			revoke(ctx, auth.EndReasonRevoked, session.Key)
			count := func() int {
				GinkgoHelper()
				return MustSucceed(
					gorp.NewRetrieve[auth.SessionKey, *auth.EndedSession]().
						Count(ctx, db),
				)
			}
			clock.Advance(idle)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(count()).To(Equal(1))
			clock.Advance(time.Second)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(count()).To(BeZero())
			Expect(svc.Authenticate(ctx, token)).Error().To(SatisfyAll(
				MatchError(auth.ErrInvalidToken),
				Not(HaveWireType("sy.auth.invalid_token.session_revoked")),
			))
		})
		It("Should give no reason for an idle end", func(ctx SpecContext) {
			_, token := logIn(ctx)
			clock.Advance(idle*5/4 + time.Second)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(svc.Authenticate(ctx, token)).Error().To(SatisfyAll(
				MatchError(auth.ErrInvalidToken),
				Not(HaveWireType("sy.auth.invalid_token.session_revoked")),
			))
		})
		It("Should tell a stream that opens as it ends", func(ctx SpecContext) {
			session, _ := logIn(ctx)
			revoke(ctx, auth.EndReasonRevoked, session.Key)
			Expect(svc.Hold(ctx, session.Key)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
		})
		It("Should ignore an unknown key", func(ctx SpecContext) {
			_, token := logIn(ctx)
			revoke(ctx, auth.EndReasonRevoked, uuid.New())
			MustSucceed(svc.Authenticate(ctx, token))
		})
	})
	Describe("An end reason that storage refuses", func() {
		var (
			failure = errors.New("disk failed")
			session auth.Session
			token   string
			restore func()
		)
		JustBeforeEach(func(ctx SpecContext) {
			session, token = logIn(ctx)
			restore = store.FailOp(hookkv.OpSet, []byte("EndedSession"), failure)
			DeferCleanup(restore)
		})
		changePassword := func(ctx SpecContext) {
			GinkgoHelper()
			changed := hash(ctx, pw, "another-password")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return pw.NewWriter(tx).SetHash(ctx, alice, changed)
			})).To(Succeed())
		}
		It("Should keep the session that a person revokes", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Revoke(ctx, auth.EndReasonRevoked, session.Key)
			})).To(MatchError(failure))
			MustSucceed(svc.Authenticate(ctx, token))
		})
		It("Should keep refusing a changed password", func(ctx SpecContext) {
			changePassword(ctx)
			Expect(svc.Authenticate(ctx, token)).Error().To(MatchError(failure))
			restore()
			Expect(svc.Authenticate(ctx, token)).Error().
				To(HaveWireType("sy.auth.invalid_token.password_changed"))
		})
		It("Should end a stream at the next check", func(ctx SpecContext) {
			ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
			defer release()
			changePassword(ctx)
			Expect(svc.CheckHolds(ctx)).To(MatchError(failure))
			Expect(ended).ToNot(BeClosed())
			restore()
			Expect(svc.CheckHolds(ctx)).To(Succeed())
			Expect(ended).To(BeClosed())
		})
	})
	Describe("Writer.Delete", func() {
		It("Should ignore unknown keys", func(ctx SpecContext) {
			Expect(endSessions(ctx, uuid.New())).To(Succeed())
		})
	})
	Describe("Hold", func() {
		It("Should reject a session that does not exist", func(ctx SpecContext) {
			Expect(
				svc.Hold(ctx, uuid.New()),
			).Error().
				To(MatchError(auth.ErrInvalidToken))
		})
		It(
			"Should end a hold whose session storage lost behind the feed",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Delete(ctx, session.Key)).To(Succeed())
				Expect(svc.CheckHolds(ctx)).To(Succeed())
				Eventually(ended).Should(BeClosed())
			},
		)
		It(
			"Should end a hold whose password changed after it was opened",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					changed := hash(ctx, pw, "changed-password")
					return pw.NewWriter(tx).SetHash(ctx, alice, changed)
				})).
					To(Succeed())
				Expect(svc.CheckHolds(ctx)).To(Succeed())
				Eventually(ended).Should(BeClosed())
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Exists(ctx, db)).To(BeFalse())
				Expect(svc.Authenticate(ctx, token)).Error().
					To(HaveWireType("sy.auth.invalid_token.password_changed"))
			},
		)
		Context("With an API key that expires", func() {
			var keys *apikey.Service
			BeforeEach(func(ctx SpecContext) {
				keys = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
					DB:    db,
					Clock: clock,
				}))
				authenticators.APIKey = keys
			})
			It("Should end its sessions once the key expires", func(ctx SpecContext) {
				expiry := apikey.Expiry{
					Variant: apikey.LifetimeExpiry{Value: telem.TimeSpan(idle / 2)},
				}
				var token string
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					_, token, err = keys.NewWriter(tx).
						Create(ctx, alice, "expiring", expiry)
					return err
				})).To(Succeed())
				session, sessionToken := MustSucceed2(svc.LogIn(ctx, auth.Proof{
					Variant: auth.APIKeyProof{
						APIKeyCredentials: auth.APIKeyCredentials{Key: token},
					},
				}, nil))
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				clock.Advance(idle / 2)
				Expect(svc.CheckHolds(ctx)).To(Succeed())
				Eventually(ended).Should(BeClosed())
				Expect(svc.Authenticate(ctx, sessionToken)).Error().
					To(MatchError(auth.ErrInvalidToken))
			})
		})
		Context("With a credential that the Core fails to read", func() {
			var err error
			BeforeEach(func() {
				err = nil
				authenticators.Password = unreadable{
					Authenticator: authenticators.Password, err: &err,
				}
			})
			It("Should return the error and keep the session", func(ctx SpecContext) {
				session, token := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				err = errors.New("disk failed")
				Expect(svc.CheckHolds(ctx)).To(MatchError(err))
				Expect(svc.Authenticate(ctx, token)).Error().To(MatchError(err))
				err = nil
				Expect(ended).ToNot(BeClosed())
				Expect(MustSucceed(svc.Authenticate(ctx, token)).Key).
					To(Equal(session.Key))
			})
		})
		It(
			"Should keep a hold whose session is live while it ends another",
			func(ctx SpecContext) {
				live, token := logIn(ctx)
				kept, releaseKept := MustSucceed2(svc.Hold(ctx, live.Key))
				defer releaseKept()
				lost, _ := logIn(ctx)
				ended, releaseEnded := MustSucceed2(svc.Hold(ctx, lost.Key))
				defer releaseEnded()
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Delete(ctx, lost.Key)).To(Succeed())
				Expect(svc.CheckHolds(ctx)).To(Succeed())
				Eventually(ended).Should(BeClosed())
				Expect(kept).ToNot(BeClosed())
				Expect(MustSucceed(svc.Authenticate(ctx, token)).Key).
					To(Equal(live.Key))
			},
		)
		It("Should check holds when nothing is held", func(ctx SpecContext) {
			Expect(svc.CheckHolds(ctx)).To(Succeed())
		})
		It(
			"Should finish a sweep when a held session is gone",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				stale, _ := logIn(ctx)
				Expect(gorp.WrapWriter[auth.SessionKey, *auth.Session](db).
					Delete(ctx, session.Key)).To(Succeed())
				clock.Advance(idle*5/4 + time.Second)
				Expect(svc.Sweep(ctx)).To(Succeed())
				Eventually(ended).Should(BeClosed())
				Expect(
					svc.NewRetrieve().Where(auth.MatchKeys(stale.Key)).Exists(ctx, db),
				).
					To(BeFalse())
			},
		)
		It(
			"Should close the channel when the session is logged out",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				Consistently(ended).ShouldNot(BeClosed())
				Expect(endSessions(ctx, session.Key)).To(Succeed())
				Eventually(ended).Should(BeClosed())
			},
		)
		It(
			"Should close the channel when the subject is deleted",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				deleteSubject(ctx, alice)
				Eventually(ended).Should(BeClosed())
			},
		)
		It(
			"Should close the channel when the credential is revoked",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
				defer release()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						RevokeCredential(ctx, auth.EndReasonRevoked, session.Credential)
				})).
					To(Succeed())
				Eventually(ended).Should(BeClosed())
			},
		)
		It(
			"Should share one channel between holders of a session",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				first, releaseFirst := MustSucceed2(svc.Hold(ctx, session.Key))
				second, releaseSecond := MustSucceed2(svc.Hold(ctx, session.Key))
				releaseFirst()
				releaseFirst()
				Expect(endSessions(ctx, session.Key)).To(Succeed())
				Eventually(first).Should(BeClosed())
				Eventually(second).Should(BeClosed())
				releaseSecond()
			},
		)
		It(
			"Should keep a held session alive past the idle timeout",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				_, release := MustSucceed2(svc.Hold(ctx, session.Key))
				clock.Advance(idle / 2)
				Expect(svc.Sweep(ctx)).To(Succeed())
				var refreshed auth.Session
				Expect(svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).
					Entry(&refreshed).Exec(ctx, db)).To(Succeed())
				Expect(refreshed.LastActive).To(Equal(telem.NewTimeStamp(clock.Now())))
				clock.Advance(idle + time.Second)
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(
					MustSucceed(svc.Authenticate(ctx, token)).Key,
				).To(Equal(session.Key))
				release()
				clock.Advance(idle*5/4 + time.Second)
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(svc.Authenticate(ctx, token)).Error().
					To(MatchError(auth.ErrInvalidToken))
			},
		)
	})
	Describe("Run", func() {
		BeforeEach(func() {
			idleTimeout = 40 * time.Millisecond
			holdCheck = 10 * time.Millisecond
		})
		It("Should sweep idle sessions until its context ends", func(ctx SpecContext) {
			session, _ := logIn(ctx)
			clock.Advance(time.Hour)
			StartRun(svc.Run)
			Eventually(func(g Gomega) {
				g.Expect(svc.NewRetrieve().
					Where(auth.MatchKeys(session.Key)).
					Exists(ctx, db)).To(BeFalse())
			}).Should(Succeed())
		})
		It("Should end a held session whose password changed", func(ctx SpecContext) {
			session, _ := logIn(ctx)
			ended, release := MustSucceed2(svc.Hold(ctx, session.Key))
			defer release()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				changed := hash(ctx, pw, "changed-password")
				return pw.NewWriter(tx).SetHash(ctx, alice, changed)
			})).To(Succeed())
			Consistently(ended).ShouldNot(BeClosed())
			StartRun(svc.Run)
			Eventually(ended).Should(BeClosed())
		})
		It("Should return an error when called twice", func(ctx SpecContext) {
			StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func() {
			stop := StartRun(svc.Run)
			Expect(svc.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
			stop()
			Expect(svc.Close()).To(Succeed())
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})
	Describe("Sweep", func() {
		It("Should store the activity this node saw instead of ending the session",
			func(ctx SpecContext) {
				session, token := logIn(ctx)
				clock.Advance(idle/4 - time.Minute)
				MustSucceed(svc.Authenticate(ctx, token))
				seen := telem.NewTimeStamp(clock.Now())
				clock.Advance(idle + 2*time.Minute)
				Expect(svc.Sweep(ctx)).To(Succeed())
				var stored auth.Session
				Expect(
					svc.NewRetrieve().Where(auth.MatchKeys(session.Key)).Entry(&stored).
						Exec(ctx, db),
				).To(Succeed())
				Expect(stored.LastActive).To(Equal(seen))
			},
		)
		It(
			"Should keep a session for a quarter period past the idle timeout",
			func(ctx SpecContext) {
				session, _ := logIn(ctx)
				clock.Advance(idle + time.Minute)
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(
					svc.NewRetrieve().
						Where(auth.MatchKeys(session.Key)).
						Exists(ctx, db),
				).To(BeTrue())
				clock.Advance(idle / 4)
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(
					svc.NewRetrieve().
						Where(auth.MatchKeys(session.Key)).
						Exists(ctx, db),
				).To(BeFalse())
			},
		)
		It(
			"Should mark the other held sessions when one ends during the sweep",
			func(ctx SpecContext) {
				kept, _ := logIn(ctx)
				_, release := MustSucceed2(svc.Hold(ctx, kept.Key))
				defer release()
				for range 50 {
					ended, _ := logIn(ctx)
					_, releaseEnded := MustSucceed2(svc.Hold(ctx, ended.Key))
					clock.Advance(time.Second)
					var wg sync.WaitGroup
					wg.Go(func() {
						defer GinkgoRecover()
						Expect(endSessions(ctx, ended.Key)).To(Succeed())
					})
					Expect(svc.Sweep(ctx)).To(Succeed())
					wg.Wait()
					releaseEnded()
					var stored auth.Session
					Expect(svc.NewRetrieve().Where(auth.MatchKeys(kept.Key)).
						Entry(&stored).Exec(ctx, db)).To(Succeed())
					Expect(stored.LastActive).To(Equal(telem.NewTimeStamp(clock.Now())))
				}
			},
		)
		It("Should end idle sessions and keep active ones", func(ctx SpecContext) {
			stale, staleToken := logIn(ctx)
			clock.Advance(idle / 2)
			fresh, freshToken := logIn(ctx)
			clock.Advance(idle*3/4 + time.Second)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(svc.NewRetrieve().Where(auth.MatchKeys(stale.Key)).Exists(ctx, db)).
				To(BeFalse())
			Expect(svc.Authenticate(ctx, staleToken)).Error().
				To(MatchError(auth.ErrInvalidToken))
			Expect(
				MustSucceed(svc.Authenticate(ctx, freshToken)).Key,
			).To(Equal(fresh.Key))
		})
	})
	Describe("Writer", func() {
		Describe("Subject", func() {
			It(
				"Should delete the credentials and sessions of a deleted subject",
				func(ctx SpecContext) {
					session, token := logIn(ctx)
					bob := subject()
					bobName := uuid.New().String()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return pw.NewWriter(tx).
							Set(ctx, bob, bobName, hash(ctx, pw, "synnax-password"))
					})).To(Succeed())
					_, bobToken := MustSucceed2(
						svc.LogIn(ctx, proof(bobName, "synnax-password"), nil),
					)
					deleteSubject(ctx, alice)
					Expect(svc.Authenticate(ctx, token)).Error().
						To(MatchError(auth.ErrInvalidToken))
					Expect(svc.NewRetrieve().Where(auth.MatchSubjects(session.Subject)).
						Exists(ctx, db)).To(BeFalse())
					Expect(
						pw.Authenticate(ctx, proof(username, "synnax-password")),
					).Error().
						To(MatchError(auth.ErrInvalidCredentials))
					MustSucceed(svc.Authenticate(ctx, bobToken))
				},
			)
		})
		Describe("Delete", func() {
			It("Should end the given sessions and keep the others", func(
				ctx SpecContext,
			) {
				ended, endedToken := logIn(ctx)
				_, keptToken := logIn(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, ended.Key, uuid.New())
				})).
					To(Succeed())
				Expect(svc.Authenticate(ctx, endedToken)).Error().
					To(MatchError(auth.ErrInvalidToken))
				MustSucceed(svc.Authenticate(ctx, keptToken))
			})
		})
		Describe("RevokeCredential", func() {
			It("Should end every session of the credential", func(ctx SpecContext) {
				first, firstToken := logIn(ctx)
				_, secondToken := logIn(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						RevokeCredential(ctx, auth.EndReasonRevoked, first.Credential)
				})).
					To(Succeed())
				for _, token := range []string{firstToken, secondToken} {
					Expect(svc.Authenticate(ctx, token)).Error().
						To(HaveWireType("sy.auth.invalid_token.session_revoked"))
				}
			})
			It("Should end the sessions of several credentials", func(ctx SpecContext) {
				a, aToken := logIn(ctx)
				bob, bobName := subject(), uuid.New().String()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return pw.NewWriter(tx).
						Set(ctx, bob, bobName, hash(ctx, pw, "synnax-password"))
				})).To(Succeed())
				b, bToken := MustSucceed2(
					svc.LogIn(ctx, proof(bobName, "synnax-password"), nil),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).RevokeCredential(
						ctx,
						auth.EndReasonRevoked,
						a.Credential,
						b.Credential,
					)
				})).To(Succeed())
				for _, token := range []string{aToken, bToken} {
					Expect(svc.Authenticate(ctx, token)).Error().
						To(MatchError(auth.ErrInvalidToken))
				}
			})
			It("Should leave other credentials alone", func(ctx SpecContext) {
				_, token := logIn(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						RevokeCredential(ctx, auth.EndReasonRevoked, uuid.New())
				})).
					To(Succeed())
				MustSucceed(svc.Authenticate(ctx, token))
			})
		})
		Describe("RevokeSubject", func() {
			It("Should end every session of the subject and no other", func(
				ctx SpecContext,
			) {
				_, firstToken := logIn(ctx)
				_, secondToken := logIn(ctx)
				bob, bobName := subject(), uuid.New().String()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return pw.NewWriter(tx).
						Set(ctx, bob, bobName, hash(ctx, pw, "synnax-password"))
				})).To(Succeed())
				_, bobToken := MustSucceed2(
					svc.LogIn(ctx, proof(bobName, "synnax-password"), nil),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).RevokeSubject(ctx, alice)
				})).To(Succeed())
				for _, token := range []string{firstToken, secondToken} {
					Expect(svc.Authenticate(ctx, token)).Error().
						To(MatchError(auth.ErrInvalidToken))
				}
				MustSucceed(svc.Authenticate(ctx, bobToken))
			})
		})
		Describe("SetCredentialVersion", func() {
			It("Should keep the sessions of the credential at its new version", func(
				ctx SpecContext,
			) {
				first, firstToken := logIn(ctx)
				_, secondToken := logIn(ctx)
				changed := hash(ctx, pw, "changed-password")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := pw.NewWriter(tx).
						SetHash(ctx, alice, changed); err != nil {
						return err
					}
					version, err := pw.Version(ctx, tx, first.Credential)
					if err != nil {
						return err
					}
					return svc.NewWriter(tx).
						SetCredentialVersion(ctx, first.Credential, version)
				})).To(Succeed())
				for _, token := range []string{firstToken, secondToken} {
					MustSucceed(svc.Authenticate(ctx, token))
				}
			})
			It("Should end the sessions when the version is stale", func(
				ctx SpecContext,
			) {
				first, token := logIn(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetCredentialVersion(
						ctx,
						first.Credential,
						first.CredentialVersion-1,
					)
				})).To(Succeed())
				Expect(svc.Authenticate(ctx, token)).Error().
					To(MatchError(auth.ErrInvalidToken))
			})
		})
		Describe("Open", func() {
			It(
				"Should open a session on the credential's version in the transaction",
				func(ctx SpecContext) {
					old, oldToken := logIn(ctx)
					var (
						session auth.Session
						token   string
					)
					changed := hash(ctx, pw, "changed-password")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := pw.NewWriter(tx).SetHash(
							ctx,
							alice,
							changed,
						); err != nil {
							return err
						}
						w := svc.NewWriter(tx)
						if err := w.RevokeCredential(
							ctx,
							auth.EndReasonRevoked,
							old.Credential,
						); err != nil {
							return err
						}
						var err error
						session, token, err = w.Open(ctx, alice, old.Credential, nil)
						return err
					})).To(Succeed())
					Expect(session.Subject).To(Equal(alice))
					Expect(session.Credential).To(Equal(old.Credential))
					Expect(svc.Authenticate(ctx, token)).To(Equal(session))
					Expect(svc.Authenticate(ctx, oldToken)).Error().
						To(MatchError(auth.ErrInvalidToken))
				},
			)
			It("Should refuse a disabled subject", func(ctx SpecContext) {
				session, _ := logIn(ctx)
				disabled.Add(alice)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, _, err := svc.NewWriter(tx).
						Open(ctx, alice, session.Credential, nil)
					return err
				})).To(HaveWireType("sy.auth.user_disabled"))
			})
			It("Should reject an unknown credential", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, _, err := svc.NewWriter(tx).Open(ctx, alice, uuid.New(), nil)
					return err
				})).
					To(MatchError(query.ErrNotFound))
			})
		})
	})
	It("Should not find a session by a stale retrieve", func(ctx SpecContext) {
		Expect(
			svc.NewRetrieve().Where(auth.MatchKeys(uuid.New())).Entry(&auth.Session{}).
				Exec(ctx, db),
		).To(MatchError(query.ErrNotFound))
	})
})
