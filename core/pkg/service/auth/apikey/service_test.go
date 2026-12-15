// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package apikey_test

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

func create(
	ctx context.Context,
	svc *apikey.Service,
	sub resource.ID,
	name string,
) (apikey.APIKey, string) {
	GinkgoHelper()
	var (
		k     apikey.APIKey
		token string
	)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		k, token, err = svc.NewWriter(tx).Create(ctx, sub, name, 0)
		return err
	})).To(Succeed())
	return k, token
}

func proof(key string) auth.Proof {
	return auth.Proof{Variant: auth.APIKeyProof{
		APIKeyCredentials: auth.APIKeyCredentials{Key: key},
	}}
}

var _ = Describe("ServiceConfig", func() {
	var cfg apikey.ServiceConfig
	BeforeEach(func() {
		cfg = apikey.ServiceConfig{
			DB:              db,
			Clock:           xtime.Real,
			Instrumentation: alamos.New("apikey-config-test"),
		}
	})
	Describe("Override", func() {
		It("Should take each field from the override when the base is zero", func() {
			result := apikey.ServiceConfig{}.Override(cfg)
			Expect(result.DB).To(Equal(db))
			Expect(result.Clock).To(Equal(xtime.Real))
			Expect(result.Instrumentation).To(Equal(cfg.Instrumentation))
		})
		It("Should keep each field from the base when the override is zero", func() {
			result := cfg.Override(apikey.ServiceConfig{})
			Expect(result.DB).To(Equal(db))
			Expect(result.Clock).To(Equal(xtime.Real))
			Expect(result.Instrumentation).To(Equal(cfg.Instrumentation))
		})
	})
})

var _ = Describe("Service", func() {
	var (
		svc   *apikey.Service
		clock *timetestutil.Clock
	)
	BeforeEach(func(ctx SpecContext) {
		clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
		svc = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
			DB:    db,
			Clock: clock,
		}))
	})
	It("Should require a DB", func(ctx SpecContext) {
		Expect(apikey.OpenService(ctx)).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
	Describe("Create", func() {
		It("Should return a key that starts with syk_", func(ctx SpecContext) {
			sub := subject()
			k, token := create(ctx, svc, sub, "ci")
			Expect(token).To(HavePrefix("syk_"))
			Expect(k.Subject).To(Equal(sub))
			Expect(k.Name).To(Equal("ci"))
			Expect(k.Created).ToNot(BeZero())
			var stored apikey.APIKey
			Expect(svc.NewRetrieve().Where(apikey.MatchKeys(k.Key)).Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Hash).To(Equal(k.Hash))
		})
		It("Should reject an invalid subject", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx).Create(ctx, resource.ID{}, "ci", 0)
				return err
			})).
				To(MatchError(ContainSubstring("subject")))
		})
		It("Should reject an empty name", func(ctx SpecContext) {
			sub := subject()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx).Create(ctx, sub, "", 0)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name: required")),
			))
		})
	})
	Describe("Idempotency", func() {
		It("Should record the keys of a create in the API key index", func(
			ctx SpecContext,
		) {
			rec := gorp.IdempotencyRecord[apikey.Key]{
				Keys: []apikey.Key{uuid.New()},
				Hash: []byte{1},
			}
			tx := DeferClose(db.OpenTx())
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Delete", func() {
		It("Should remove the data that a keyed create stored", func(ctx SpecContext) {
			k, _ := create(ctx, svc, subject(), "ci")
			rec := gorp.IdempotencyRecord[apikey.Key]{
				Keys: []apikey.Key{k.Key},
				Hash: []byte{1},
				Data: []byte("sealed"),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, k.Key)
			})).To(Succeed())
			rec.Data = nil
			Expect(svc.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Authenticate", func() {
		It("Should prove the key's subject and credential", func(ctx SpecContext) {
			sub := subject()
			k, token := create(ctx, svc, sub, "ci")
			Expect(svc.Authenticate(ctx, proof(token))).To(Equal(auth.Identity{
				Subject:    sub,
				Credential: k.Key,
				Version:    k.Created,
			}))
		})
		It("Should reject a wrong secret", func(ctx SpecContext) {
			k, _ := create(ctx, svc, subject(), "ci")
			wrong, _ := MustSucceed2(auth.NewToken("syk_", k.Key))
			Expect(svc.Authenticate(ctx, proof(wrong))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should store the SHA-384 hash of the secret", func(ctx SpecContext) {
			k, token := create(ctx, svc, subject(), "ci")
			_, secret := MustSucceed2(auth.ParseToken("syk_", token))
			Expect(k.Hash).To(Equal(auth.HashSecret(secret)))
		})
		Describe("With a SHA-256 hash from an earlier release", func() {
			var (
				k      apikey.APIKey
				token  string
				legacy []byte
			)
			BeforeEach(func(ctx SpecContext) {
				k, token = create(ctx, svc, subject(), "ci")
				_, secret := MustSucceed2(auth.ParseToken("syk_", token))
				sum := sha256.Sum256(secret)
				legacy = sum[:]
				k.Hash = legacy
				Expect(gorp.WrapWriter[apikey.Key, apikey.APIKey](db).Set(ctx, k)).
					To(Succeed())
			})
			storedHash := func(ctx SpecContext) []byte {
				GinkgoHelper()
				var stored apikey.APIKey
				Expect(svc.NewRetrieve().Where(apikey.MatchKeys(k.Key)).
					Entry(&stored).Exec(ctx, db)).To(Succeed())
				return stored.Hash
			}
			It(
				"Should accept the key and store its SHA-384 hash",
				func(ctx SpecContext) {
					_, secret := MustSucceed2(auth.ParseToken("syk_", token))
					MustSucceed(svc.Authenticate(ctx, proof(token)))
					Expect(storedHash(ctx)).To(Equal(auth.HashSecret(secret)))
					MustSucceed(svc.Authenticate(ctx, proof(token)))
				},
			)
			It("Should reject a wrong secret and keep the hash", func(ctx SpecContext) {
				wrong, _ := MustSucceed2(auth.NewToken("syk_", k.Key))
				Expect(svc.Authenticate(ctx, proof(wrong))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
				Expect(storedHash(ctx)).To(Equal(legacy))
			})
		})
		It("Should reject an unknown key", func(ctx SpecContext) {
			token, _ := MustSucceed2(auth.NewToken("syk_", uuid.New()))
			Expect(svc.Authenticate(ctx, proof(token))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should reject a malformed key", func(ctx SpecContext) {
			_, token := create(ctx, svc, subject(), "ci")
			session := strings.Replace(token, "syk_", "sys_", 1)
			Expect(svc.Authenticate(ctx, proof(session))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should reject an empty key", func(ctx SpecContext) {
			Expect(svc.Authenticate(ctx, proof(""))).Error().
				To(MatchError(ContainSubstring("key: required")))
		})
		It("Should reject a proof for another method", func(ctx SpecContext) {
			Expect(svc.Authenticate(ctx, auth.Proof{Variant: auth.PasswordProof{}})).
				Error().To(MatchError(validate.ErrValidation))
		})
	})
	Describe("Version", func() {
		It("Should return when the key was created", func(ctx SpecContext) {
			k, _ := create(ctx, svc, subject(), "ci")
			Expect(svc.Version(ctx, db, k.Key)).To(Equal(k.Created))
		})
		It("Should return a not found error for an unknown key", func(ctx SpecContext) {
			Expect(svc.Version(ctx, db, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
	Describe("Delete", func() {
		It("Should remove only the given keys", func(ctx SpecContext) {
			sub := subject()
			gone, goneToken := create(ctx, svc, sub, "gone")
			_, keptToken := create(ctx, svc, sub, "kept")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			Expect(svc.NewRetrieve().Where(apikey.MatchKeys(gone.Key)).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(svc.Authenticate(ctx, proof(goneToken))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			MustSucceed(svc.Authenticate(ctx, proof(keptToken)))
		})
		It("Should ignore unknown keys", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, uuid.New())
			})).To(Succeed())
		})
	})
	Describe("Expiry", func() {
		var (
			expires telem.TimeStamp
			k       apikey.APIKey
			token   string
		)
		BeforeEach(func(ctx SpecContext) {
			expires = telem.NewTimeStamp(clock.Now().Add(time.Hour))
			sub := subject()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				k, token, err = svc.NewWriter(tx).
					Create(ctx, sub, "expiring", expires)
				return err
			})).To(Succeed())
		})
		It("Should store the expiry", func() {
			Expect(k.Expires).To(Equal(expires))
		})
		It("Should log in until the key expires", func(ctx SpecContext) {
			clock.Advance(time.Hour - time.Second)
			MustSucceed(svc.Authenticate(ctx, proof(token)))
			Expect(svc.Version(ctx, db, k.Key)).To(Equal(k.Created))
		})
		It("Should not report a key expired before its expiry", func() {
			clock.Advance(time.Hour - time.Second)
			Expect(svc.Expired(k)).To(BeFalse())
		})
		It("Should report a key expired at its expiry", func() {
			clock.Advance(time.Hour)
			Expect(svc.Expired(k)).To(BeTrue())
		})
		It("Should reject an expired key", func(ctx SpecContext) {
			clock.Advance(time.Hour)
			Expect(svc.Authenticate(ctx, proof(token))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(svc.Version(ctx, db, k.Key)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		DescribeTable(
			"Should refuse to store a key that does not expire after it is created",
			func(ctx SpecContext, before telem.TimeSpan) {
				sub := subject()
				expires := telem.NewTimeStamp(clock.Now()).Add(-before)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, _, err := svc.NewWriter(tx).Create(ctx, sub, "ci", expires)
					return err
				})).To(MatchError(ContainSubstring("expires: must be in the future")))
			},
			Entry("at its creation", telem.TimeSpan(0)),
			Entry("before its creation", telem.Second),
		)
		It("Should give a key with a zero expiry the maximum expiry", func(
			ctx SpecContext,
		) {
			never, _ := create(ctx, svc, subject(), "never")
			Expect(never.Expires).To(Equal(telem.TimeStampMax))
		})
		It("Should never expire a key with the maximum expiry", func(ctx SpecContext) {
			sub := subject()
			var never string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				_, never, err = svc.NewWriter(tx).
					Create(ctx, sub, "never", telem.TimeStampMax)
				return err
			})).To(Succeed())
			clock.Advance(100 * 365 * 24 * time.Hour)
			MustSucceed(svc.Authenticate(ctx, proof(never)))
		})
	})
	Describe("Expires", func() {
		var now telem.TimeStamp
		BeforeEach(func() { now = telem.NewTimeStamp(clock.Now()) })
		Describe("Without a maximum lifetime", func() {
			It("Should never expire the longest key", func() {
				Expect(svc.MaxLifetime()).To(Equal(telem.TimeSpan(0)))
				Expect(svc.Expires(apikey.Expiry{Variant: apikey.LongestExpiry{}})).
					To(Equal(telem.TimeStampMax))
			})
			It("Should read a missing expiry as the longest", func() {
				Expect(svc.Expires(apikey.Expiry{})).To(Equal(telem.TimeStampMax))
			})
			It("Should end a lifetime after it passes", func() {
				Expect(svc.Expires(apikey.Expiry{
					Variant: apikey.LifetimeExpiry{Value: 1000 * telem.Day},
				})).To(Equal(now.Add(1000 * telem.Day)))
			})
			It("Should keep a time in the future", func() {
				at := now.Add(telem.Hour)
				Expect(svc.Expires(apikey.Expiry{Variant: apikey.AtExpiry{Value: at}})).
					To(Equal(at))
			})
			DescribeTable("Should reject an expiry that is not in the future",
				func(expiry apikey.Expiry, msg string) {
					Expect(svc.Expires(expiry)).Error().
						To(MatchError(ContainSubstring(msg)))
				},
				Entry(
					"a zero lifetime",
					apikey.Expiry{
						Variant: apikey.LifetimeExpiry{},
					},
					"must be positive",
				),
				Entry("a negative lifetime",
					apikey.Expiry{Variant: apikey.LifetimeExpiry{Value: -telem.Second}},
					"must be positive",
				),
				Entry("a zero time",
					apikey.Expiry{Variant: apikey.AtExpiry{}}, "must be in the future"),
			)
			It("Should reject a time of now", func() {
				Expect(
					svc.Expires(apikey.Expiry{Variant: apikey.AtExpiry{Value: now}}),
				).
					Error().
					To(MatchError(ContainSubstring("must be in the future")))
			})
		})
		Describe("With a maximum lifetime", func() {
			var capped *apikey.Service
			BeforeEach(func(ctx SpecContext) {
				other := DeferClose(gorp.Wrap(memkv.New()))
				StartRun(other.Run)
				capped = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
					DB:          other,
					Clock:       clock,
					MaxLifetime: telem.Day,
				}))
			})
			It("Should report the maximum lifetime", func() {
				Expect(capped.MaxLifetime()).To(Equal(telem.Day))
			})
			It("Should end the longest key at the maximum lifetime", func() {
				Expect(capped.Expires(apikey.Expiry{Variant: apikey.LongestExpiry{}})).
					To(Equal(now.Add(telem.Day)))
			})
			It(
				"Should end a key with a missing expiry at the maximum lifetime",
				func() {
					Expect(
						capped.Expires(apikey.Expiry{}),
					).To(Equal(now.Add(telem.Day)))
				},
			)
			It("Should accept a lifetime equal to the maximum", func() {
				Expect(capped.Expires(apikey.Expiry{
					Variant: apikey.LifetimeExpiry{Value: telem.Day},
				})).To(Equal(now.Add(telem.Day)))
			})
			It("Should reject a lifetime one nanosecond past the maximum", func() {
				Expect(capped.Expires(apikey.Expiry{
					Variant: apikey.LifetimeExpiry{Value: telem.Day + 1},
				})).Error().To(MatchError(ContainSubstring("must be at most")))
			})
			It("Should accept a time at the maximum lifetime from now", func() {
				at := now.Add(telem.Day)
				Expect(capped.Expires(apikey.Expiry{
					Variant: apikey.AtExpiry{Value: at},
				})).To(Equal(at))
			})
			It("Should reject a time one nanosecond past the maximum lifetime", func() {
				Expect(capped.Expires(apikey.Expiry{
					Variant: apikey.AtExpiry{Value: now.Add(telem.Day + 1)},
				})).Error().To(MatchError(ContainSubstring("must be at most")))
			})
		})
	})
	Describe("Subject", func() {
		It("Should delete every key of a subject when the subject is deleted", func(
			ctx SpecContext,
		) {
			gone, kept := subject(), subject()
			create(ctx, svc, gone, "a")
			create(ctx, svc, gone, "b")
			create(ctx, svc, kept, "c")
			deleteSubject(ctx, gone)
			var keys []apikey.APIKey
			Expect(svc.NewRetrieve().Where(apikey.MatchSubjects(gone, kept)).
				Entries(&keys).Exec(ctx, db)).To(Succeed())
			Expect(keys).To(HaveLen(1))
			Expect(keys[0].Subject).To(Equal(kept))
		})

		It("Should remove the data of a key that the subject delete removes", func(
			ctx SpecContext,
		) {
			gone := subject()
			k, _ := create(ctx, svc, gone, "a")
			rec := gorp.IdempotencyRecord[apikey.Key]{
				Keys: []apikey.Key{k.Key},
				Hash: []byte{1},
				Data: []byte("sealed"),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			deleteSubject(ctx, gone)
			rec.Data = nil
			Expect(svc.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})
	})
})
