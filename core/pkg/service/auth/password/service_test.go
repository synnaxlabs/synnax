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
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

func proof(username, pwd string) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Credentials: auth.Credentials{Username: username, Password: pwd},
	}}
}

func storedHash(
	ctx context.Context,
	svc *password.Service,
	subject resource.ID,
) []byte {
	GinkgoHelper()
	var p password.Password
	Expect(svc.NewRetrieve().Where(password.MatchSubjects(subject)).Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return open(p)
}

// pbkdf2SHA256 returns the PBKDF2 hash with HMAC-SHA-256 and one iteration that a Core
// with FIPS stored before HMAC-SHA-512.
func pbkdf2SHA256(plaintext string) []byte {
	GinkgoHelper()
	salt := []byte("0123456789abcdef")
	key := MustSucceed(pbkdf2.Key(sha256.New, plaintext, salt, 1, sha256.Size))
	return fmt.Appendf(nil,
		"$pbkdf2-sha256$i=1$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

// pbkdf2SHA512 returns the PBKDF2 hash with HMAC-SHA-512 of "p".
func pbkdf2SHA512(iterations int) []byte {
	GinkgoHelper()
	salt := []byte("0123456789abcdef")
	key := MustSucceed(
		pbkdf2.Key(sha512.New, "p", salt, iterations, sha512.Size),
	)
	return fmt.Appendf(nil,
		"$pbkdf2-sha512$i=%d$%s$%s",
		iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

// argon2idHash returns the Argon2id hash of "p" with memory in KiB and time.
func argon2idHash(memory, time uint32) []byte {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("p"), salt, time, memory, 1, 32)
	return fmt.Appendf(nil,
		"$argon2id$v=%d$m=%d,t=%d,p=1$%s$%s",
		argon2.Version,
		memory,
		time,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

// createHash bypasses the writer to plant a hash made by any algorithm, encrypted as
// the service stores it.
func createHash(
	ctx context.Context,
	db *gorp.DB,
	subject resource.ID,
	username string,
	hash []byte,
) {
	GinkgoHelper()
	key := uuid.New()
	Expect(
		gorp.WrapWriter[password.Key, *password.Password](
			db,
		).Set(ctx, &password.Password{
			Key:      key,
			Subject:  subject,
			Username: username,
			Hash:     aead.Seal(nil, nil, hash, key[:]),
		}),
	).To(Succeed())
}

// createCleared plants a password whose hash a reset of the secrets key cleared.
func createCleared(
	ctx context.Context,
	db *gorp.DB,
	subject resource.ID,
	username string,
) {
	GinkgoHelper()
	Expect(
		gorp.WrapWriter[password.Key, *password.Password](
			db,
		).Set(ctx, &password.Password{
			Key:      uuid.New(),
			Subject:  subject,
			Username: username,
		}),
	).To(Succeed())
}

var _ = Describe("ServiceConfig", func() {
	var cfg password.ServiceConfig
	BeforeEach(func() {
		cfg = password.ServiceConfig{
			DB:                  db,
			Cipher:              aead,
			FIPS:                new(true),
			WeakHashes:          new(true),
			MaxConcurrentHashes: 3,
			HashWait:            time.Second,
		}
	})
	Describe("Override", func() {
		It("Should take each field from the override when the base is zero", func() {
			result := password.ServiceConfig{}.Override(cfg)
			Expect(result.DB).To(Equal(db))
			Expect(result.Cipher).To(BeIdenticalTo(aead))
			Expect(*result.FIPS).To(BeTrue())
			Expect(*result.WeakHashes).To(BeTrue())
			Expect(result.MaxConcurrentHashes).To(Equal(3))
			Expect(result.HashWait).To(Equal(time.Second))
		})
		It("Should keep each field from the base when the override is zero", func() {
			result := cfg.Override(password.ServiceConfig{})
			Expect(result.DB).To(Equal(db))
			Expect(result.Cipher).To(BeIdenticalTo(aead))
			Expect(*result.FIPS).To(BeTrue())
			Expect(*result.WeakHashes).To(BeTrue())
		})
	})
	Describe("Validate", func() {
		It("Should succeed when every required field is set", func() {
			Expect(cfg.Validate()).To(Succeed())
		})
		It("Should return an error when DB is nil", func() {
			cfg.DB = nil
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("db: must be non-nil")))
		})
		It("Should return an error when Cipher is nil", func() {
			cfg.Cipher = nil
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("cipher: must be non-nil")))
		})
		It("Should return an error when FIPS is nil", func() {
			cfg.FIPS = nil
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("fips: must be non-nil")))
		})
		It("Should return an error when WeakHashes is nil", func() {
			cfg.WeakHashes = nil
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("weak_hashes: must be non-nil")))
		})
		It("Should return an error when MaxConcurrentHashes is zero", func() {
			cfg.MaxConcurrentHashes = 0
			Expect(cfg.Validate()).To(MatchError(ContainSubstring(
				"max_concurrent_hashes",
			)))
		})
		It("Should return an error when HashWait is zero", func() {
			cfg.HashWait = 0
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("hash_wait")))
		})
	})
})

var _ = Describe("OpenService", func() {
	It("Should return an error when the config is invalid", func(ctx SpecContext) {
		Expect(password.OpenService(ctx, password.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})

var _ = Describe("Service", func() {
	var (
		svc      *password.Service
		alice    resource.ID
		username string
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     aead,
			DB:         db,
			WeakHashes: new(true),
		}))
		alice = subject()
		username = uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, alice, username, hash(ctx, svc, "synnax-password"))
		})).To(Succeed())
	})
	Describe("Observe", func() {
		It("Should notify after a committed change", func(ctx SpecContext) {
			changed := make(chan password.Key, 1)
			DeferCleanup(svc.Observe().OnChange(func(
				_ context.Context,
				r gorp.TxReader[password.Key, *password.Password],
			) {
				for c := range r {
					changed <- c.Key
				}
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					SetHash(ctx, alice, hash(ctx, svc, "another-password"))
			})).To(Succeed())
			var p password.Password
			Expect(svc.NewRetrieve().Where(password.MatchSubjects(alice)).Entry(&p).
				Exec(ctx, db)).To(Succeed())
			Eventually(changed).Should(Receive(Equal(p.Key)))
		})
	})
	Describe("Authenticate", func() {
		It("Should return the identity the password proves", func(ctx SpecContext) {
			identity := MustSucceed(
				svc.Authenticate(ctx, proof(username, "synnax-password")),
			)
			Expect(identity.Subject).To(Equal(alice))
			var p password.Password
			Expect(svc.NewRetrieve().Where(password.MatchSubjects(alice)).Entry(&p).
				Exec(ctx, db)).To(Succeed())
			Expect(identity.Credential).To(Equal(p.Key))
			Expect(identity.Version).To(Equal(p.Created))
		})
		It(
			"Should return the same error for a wrong password and an unknown username",
			func(ctx SpecContext) {
				Expect(svc.Authenticate(ctx, proof(username, "wrong"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
				Expect(
					svc.Authenticate(ctx, proof("nobody", "synnax-password")),
				).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
		)
		It("Should reject a proof of another method", func(ctx SpecContext) {
			Expect(svc.Authenticate(ctx, auth.Proof{})).Error().
				To(MatchError(validate.ErrValidation))
		})
		It("Should reject empty credentials", func(ctx SpecContext) {
			Expect(svc.Authenticate(ctx, proof(username, ""))).Error().
				To(MatchError(ContainSubstring("password: required")))
		})
		It(
			"Should check a bcrypt hash and store it again as PBKDF2",
			func(ctx SpecContext) {
				bob := subject()
				hash := MustSucceed(
					bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
				)
				createHash(ctx, db, bob, uuid.New().String(), hash)
				var p password.Password
				Expect(svc.NewRetrieve().Where(password.MatchSubjects(bob)).Entry(&p).
					Exec(ctx, db)).To(Succeed())
				Expect(
					MustSucceed(svc.Authenticate(ctx, proof(p.Username, "p"))).Subject,
				).
					To(Equal(bob))
				Expect(storedHash(ctx, svc, bob)).To(HavePrefix("$pbkdf2-sha512$"))
				MustSucceed(svc.Authenticate(ctx, proof(p.Username, "p")))
				Expect(svc.Authenticate(ctx, proof(p.Username, "wrong"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
		)
		DescribeTable(
			"Should fail on a malformed hash without blaming the password",
			func(ctx SpecContext, hash string) {
				bob := subject()
				name := uuid.New().String()
				createHash(ctx, db, bob, name, []byte(hash))
				Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().To(SatisfyAll(
					MatchError(ContainSubstring("malformed")),
					Not(MatchError(auth.ErrInvalidCredentials)),
				))
			},
			Entry("argon2id with too few parts", "$argon2id$garbage"),
			Entry("argon2id with a bad salt", "$argon2id$v=19$m=1,t=1,p=1$!!$AAAA"),
			Entry("argon2id with a bad key", "$argon2id$v=19$m=1,t=1,p=1$AAAA$!!"),
			Entry("argon2id with bad parameters", "$argon2id$v=19$m=x$AAAA$AAAA"),
			Entry("pbkdf2 with bad parameters", "$pbkdf2-sha256$i=x$AAAA$AAAA"),
			Entry("bcrypt with a bad body", "$2a$garbage"),
		)
		// Each entry is one step outside its bound, so a check that ignores the bound
		// fails the spec and does not exhaust the machine.
		DescribeTable("Should refuse a hash with parameters outside the bounds",
			func(ctx SpecContext, prefix string, keyLen int) {
				name := uuid.New().String()
				createHash(ctx, db, subject(), name, fmt.Appendf(nil,
					"%s$%s$%s",
					prefix,
					base64.RawStdEncoding.EncodeToString(make([]byte, 16)),
					base64.RawStdEncoding.EncodeToString(make([]byte, keyLen)),
				))
				Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().To(SatisfyAll(
					MatchError(ContainSubstring("malformed")),
					Not(MatchError(auth.ErrInvalidCredentials)),
				))
			},
			Entry("argon2id with no memory", "$argon2id$v=19$m=0,t=1,p=1", 32),
			Entry(
				"argon2id with too little memory for its threads",
				"$argon2id$v=19$m=15,t=1,p=2",
				32,
			),
			Entry(
				"argon2id with too much memory",
				"$argon2id$v=19$m=65537,t=1,p=1",
				32,
			),
			Entry("argon2id with no passes", "$argon2id$v=19$m=8,t=0,p=1", 32),
			Entry("argon2id with too many passes", "$argon2id$v=19$m=8,t=5,p=1", 32),
			Entry("argon2id with no threads", "$argon2id$v=19$m=8,t=1,p=0", 32),
			Entry("argon2id with too many threads", "$argon2id$v=19$m=64,t=1,p=5", 32),
			Entry("argon2id with an empty key", "$argon2id$v=19$m=8,t=1,p=1", 0),
			Entry("argon2id with a short key", "$argon2id$v=19$m=8,t=1,p=1", 31),
			Entry("argon2id with a long key", "$argon2id$v=19$m=8,t=1,p=1", 65),
			Entry("pbkdf2 with no iterations", "$pbkdf2-sha512$i=0", 64),
			Entry("pbkdf2 with negative iterations", "$pbkdf2-sha512$i=-1", 64),
			Entry("pbkdf2 with too many iterations", "$pbkdf2-sha512$i=1000001", 64),
			Entry("pbkdf2 with an empty key", "$pbkdf2-sha256$i=1", 0),
			Entry("pbkdf2 with a short key", "$pbkdf2-sha256$i=1", 31),
			Entry("pbkdf2 with a long key", "$pbkdf2-sha256$i=1", 65),
		)
		It("Should refuse a bcrypt hash with too high a cost", func(ctx SpecContext) {
			name := uuid.New().String()
			hash := MustSucceed(
				bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
			)
			createHash(ctx, db, subject(), name, bytes.Replace(
				hash,
				[]byte("$04$"),
				[]byte("$13$"),
				1,
			))
			Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().To(SatisfyAll(
				MatchError(ContainSubstring("malformed")),
				Not(MatchError(auth.ErrInvalidCredentials)),
			))
		})
		DescribeTable("Should accept the parameters that each version stores",
			func(ctx SpecContext, stored func() []byte) {
				name := uuid.New().String()
				createHash(ctx, db, subject(), name, stored())
				MustSucceed(svc.Authenticate(ctx, proof(name, "p")))
			},
			Entry("bcrypt, before 0.60", func() []byte {
				return MustSucceed(
					bcrypt.GenerateFromPassword([]byte("p"), bcrypt.DefaultCost),
				)
			}),
			Entry("Argon2id, from 0.60", func() []byte {
				return argon2idHash(19*1024, 2)
			}),
			Entry("PBKDF2 with HMAC-SHA-256, from 0.60 with FIPS", func() []byte {
				salt := []byte("0123456789abcdef")
				return fmt.Appendf(nil,
					"$pbkdf2-sha256$i=600000$%s$%s",
					base64.RawStdEncoding.EncodeToString(salt),
					base64.RawStdEncoding.EncodeToString(MustSucceed(
						pbkdf2.Key(sha256.New, "p", salt, 600_000, sha256.Size),
					)),
				)
			}),
			Entry("PBKDF2 with HMAC-SHA-512, now", func() []byte {
				return pbkdf2SHA512(220_000)
			}),
		)
		DescribeTable(
			"Should reject the plaintext of the dummy hashes as a wrong password",
			func(ctx SpecContext, user func(context.Context) string) {
				Expect(svc.Authenticate(ctx, proof(user(ctx), "dummy"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
			Entry(
				"for a current hash",
				func(context.Context) string { return username },
			),
			Entry("for an Argon2id hash", func(ctx context.Context) string {
				name := uuid.New().String()
				createHash(ctx, db, subject(), name, argon2idHash(8, 1))
				return name
			}),
			Entry("for an unknown username", func(context.Context) string {
				return "nobody"
			}),
			Entry("for a cleared hash", func(ctx context.Context) string {
				name := uuid.New().String()
				createCleared(ctx, db, subject(), name)
				return name
			}),
		)
		It("Should reject each password for a cleared hash", func(ctx SpecContext) {
			name := uuid.New().String()
			createCleared(ctx, db, subject(), name)
			Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(svc.Authenticate(ctx, proof(name, ""))).Error().
				To(MatchError(validate.ErrValidation))
		})
		DescribeTable(
			"Should reject a wrong password and keep the hash of each algorithm",
			func(ctx SpecContext, stored func() []byte) {
				bob := subject()
				name := uuid.New().String()
				hash := stored()
				createHash(ctx, db, bob, name, hash)
				Expect(svc.Authenticate(ctx, proof(name, "wrong"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
				Expect(storedHash(ctx, svc, bob)).To(Equal(hash))
			},
			Entry("PBKDF2 with HMAC-SHA-512", func() []byte {
				return pbkdf2SHA512(1)
			}),
			Entry(
				"PBKDF2 with HMAC-SHA-256",
				func() []byte { return pbkdf2SHA256("p") },
			),
			Entry("Argon2id", func() []byte { return argon2idHash(8, 1) }),
			Entry("bcrypt", func() []byte {
				return MustSucceed(
					bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
				)
			}),
		)
	})
	It("Should keep a PBKDF2 hash from a Core with FIPS", func(ctx SpecContext) {
		bob := subject()
		name := uuid.New().String()
		fipsDB := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(fipsDB.Run)
		fips := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     aead,
			DB:         fipsDB,
			FIPS:       new(true),
			WeakHashes: new(true),
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, bob, name, hash(ctx, fips, "synnax-password"))
		})).To(Succeed())
		stored := storedHash(ctx, svc, bob)
		Expect(stored).To(HavePrefix("$pbkdf2-sha512$"))
		MustSucceed(svc.Authenticate(ctx, proof(name, "synnax-password")))
		Expect(storedHash(ctx, svc, bob)).To(Equal(stored))
	})
	It(
		"Should check and replace a PBKDF2 hash with HMAC-SHA-256",
		func(ctx SpecContext) {
			bob := subject()
			name := uuid.New().String()
			createHash(ctx, db, bob, name, pbkdf2SHA256("p"))
			MustSucceed(svc.Authenticate(ctx, proof(name, "p")))
			Expect(storedHash(ctx, svc, bob)).To(HavePrefix("$pbkdf2-sha512$"))
		},
	)
	It("Should log in with a common password that is already stored", func(
		ctx SpecContext,
	) {
		bob := subject()
		name := uuid.New().String()
		createHash(ctx, db, bob, name, pbkdf2SHA256("manchesterunited"))
		Expect(MustSucceed(
			svc.Authenticate(ctx, proof(name, "manchesterunited")),
		).Subject).To(Equal(bob))
		// the login stored the same password again with the current hash
		Expect(storedHash(ctx, svc, bob)).To(HavePrefix("$pbkdf2-sha512$"))
		MustSucceed(svc.Authenticate(ctx, proof(name, "manchesterunited")))
	})
	Describe("Hash", func() {
		DescribeTable("Should refuse a password outside the limits",
			func(ctx SpecContext, plaintext, limit string) {
				Expect(svc.Hash(ctx, plaintext)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("password: must be "+limit)),
				))
			},
			Entry("empty", "", "at least 15 characters"),
			Entry("14 characters", strings.Repeat("a", 14), "at least 15 characters"),
			Entry(
				"14 characters of 2 bytes each",
				strings.Repeat("é", 14),
				"at least 15 characters",
			),
			Entry("257 characters", strings.Repeat("a", 257), "at most 256 characters"),
		)
		DescribeTable("Should hash a password at the limits",
			func(ctx SpecContext, plaintext string) {
				MustSucceed(svc.Hash(ctx, plaintext))
			},
			Entry("15 characters", strings.Repeat("a", 14)+"b"),
			Entry("15 characters of 4 bytes each", strings.Repeat("🔑", 15)),
			Entry("256 characters", strings.Repeat("a", 256)),
			Entry("256 characters of 4 bytes each", strings.Repeat("🔑", 256)),
			Entry("15 spaces", strings.Repeat(" ", 15)),
		)
		DescribeTable("Should refuse a common password",
			func(ctx SpecContext, plaintext string) {
				Expect(svc.Hash(ctx, plaintext)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("password: is too common")),
				))
			},
			Entry("lowercase", "manchesterunited"),
			Entry("mixed case", "ManchesterUnited"),
			Entry("uppercase", "1Q2W3E4R5T6Y7U8I"),
			Entry("first on the list", "***************"),
			Entry("last on the list", "zzzzzzzzzzzzzzz"),
		)
		DescribeTable("Should hash a password that is not common",
			func(ctx SpecContext, plaintext string) {
				MustSucceed(svc.Hash(ctx, plaintext))
			},
			Entry("not on the list", "synnax-test-password"),
			Entry("one more character than a common one", "manchesterunited-"),
			Entry("two common ones in a row", "zzzzzzzzzzzzzzz\nzzzzzzzzzzzzzzz"),
		)
	})
	Describe("HashProven", func() {
		credentials := func(password string) auth.PasswordProof {
			return auth.PasswordProof{Username: username, Password: password}
		}
		It("Should reject a wrong proof", func(ctx SpecContext) {
			Expect(
				svc.HashProven(ctx, credentials("wrong"), "the-new-password"),
			).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should refuse a short new password after a short stored one proves", func(
			ctx SpecContext,
		) {
			name := uuid.New().String()
			createHash(ctx, db, subject(), name, pbkdf2SHA256("p"))
			proven := auth.PasswordProof{Username: name, Password: "p"}
			Expect(svc.HashProven(ctx, proven, "new")).Error().
				To(MatchError(ContainSubstring("must be at least 15 characters")))
			MustSucceed(svc.HashProven(ctx, proven, "the-new-password"))
		})
		It("Should refuse a common new password after a common stored one proves", func(
			ctx SpecContext,
		) {
			name := uuid.New().String()
			createHash(ctx, db, subject(), name, pbkdf2SHA256("manchesterunited"))
			proven := auth.PasswordProof{Username: name, Password: "manchesterunited"}
			Expect(svc.HashProven(ctx, proven, "passwordpassword")).Error().
				To(MatchError(ContainSubstring("password: is too common")))
			MustSucceed(svc.HashProven(ctx, proven, "the-new-password"))
		})
		It("Should return a zero hash for an empty new password", func(
			ctx SpecContext,
		) {
			Expect(svc.HashProven(ctx, credentials("synnax-password"), "")).Error().
				To(MatchError(validate.ErrValidation))
		})
	})
	Describe("NewRetrieve", func() {
		var bob resource.ID
		BeforeEach(func(ctx SpecContext) {
			bob = subject()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(
						ctx,
						bob,
						uuid.New().String(),
						hash(ctx, svc, "synnax-password"),
					)
			})).To(Succeed())
		})
		It("Should find a password by key", func(ctx SpecContext) {
			var p password.Password
			Expect(svc.NewRetrieve().Where(password.MatchSubjects(alice)).Entry(&p).
				Exec(ctx, db)).To(Succeed())
			var byKey password.Password
			Expect(svc.NewRetrieve().Where(password.MatchKeys(p.Key)).Entry(&byKey).
				Exec(ctx, db)).To(Succeed())
			Expect(byKey).To(Equal(p))
		})
		It("Should compose filters", func(ctx SpecContext) {
			var ps []password.Password
			Expect(svc.NewRetrieve().Where(password.Or(
				password.MatchSubjects(alice),
				password.MatchSubjects(bob),
			)).Entries(&ps).Exec(ctx, db)).To(Succeed())
			Expect(ps).To(HaveLen(2))
			Expect(svc.NewRetrieve().Where(password.And(
				password.MatchSubjects(alice),
				password.Not(password.MatchSubjects(alice)),
			)).Count(ctx, db)).To(Equal(0))
			Expect(svc.NewRetrieve().Where(password.Match(
				func(_ gorp.Context, _ password.Retrieve, p *password.Password) (bool, error) {
					return p.Subject == bob, nil
				},
			)).Count(ctx, db)).To(Equal(1))
		})
		It("Should page through passwords", func(ctx SpecContext) {
			both := password.Or(
				password.MatchSubjects(alice),
				password.MatchSubjects(bob),
			)
			var first, second []password.Password
			Expect(svc.NewRetrieve().Where(both).Limit(1).Entries(&first).
				Exec(ctx, db)).To(Succeed())
			Expect(first).To(HaveLen(1))
			Expect(svc.NewRetrieve().Where(both).Limit(1).After(first[0].Key).
				Entries(&second).Exec(ctx, db)).To(Succeed())
			Expect(second).To(HaveLen(1))
			Expect(first[0].Key).ToNot(Equal(second[0].Key))
		})
	})
	Describe("Version", func() {
		It("Should move each time the password is set", func(ctx SpecContext) {
			identity := MustSucceed(
				svc.Authenticate(ctx, proof(username, "synnax-password")),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					SetHash(ctx, alice, hash(ctx, svc, "changed-password"))
			})).To(Succeed())
			changed := MustSucceed(svc.Version(ctx, db, identity.Credential))
			Expect(changed).To(BeNumerically(">", identity.Version))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, alice, username, hash(ctx, svc, "another-password"))
			})).To(Succeed())
			Expect(svc.Version(ctx, db, identity.Credential)).
				To(BeNumerically(">", changed))
		})
		It(
			"Should return a not found error for an unknown credential",
			func(ctx SpecContext) {
				Expect(svc.Version(ctx, db, uuid.New())).Error().
					To(MatchError(query.ErrNotFound))
			},
		)
	})
	Describe("Unapproved", func() {
		var (
			ownDB  *gorp.DB
			ownSvc *password.Service
		)
		BeforeEach(func(ctx SpecContext) {
			ownDB = DeferClose(gorp.Wrap(memkv.New()))
			StartRun(ownDB.Run)
			ownSvc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
				Cipher:     aead,
				DB:         ownDB,
				WeakHashes: new(true),
			}))
		})
		owner := func() resource.ID { return user.User{Key: uuid.New()}.ResourceID() }
		DescribeTable(
			"Should name each user whose hash is not PBKDF2",
			func(ctx SpecContext, hash func() []byte) {
				name := uuid.New().String()
				createHash(ctx, ownDB, owner(), name, hash())
				Expect(ownSvc.Unapproved(ctx, ownDB)).To(ContainElement(name))
			},
			Entry("Argon2id", func() []byte { return argon2idHash(8, 1) }),
			Entry("bcrypt", func() []byte {
				return MustSucceed(
					bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
				)
			}),
		)
		DescribeTable(
			"Should not name a user whose hash is PBKDF2",
			func(ctx SpecContext, hash func() []byte) {
				name := uuid.New().String()
				createHash(ctx, ownDB, owner(), name, hash())
				Expect(ownSvc.Unapproved(ctx, ownDB)).ToNot(ContainElement(name))
			},
			Entry("HMAC-SHA-512", func() []byte { return pbkdf2SHA512(1) }),
			Entry("HMAC-SHA-256", func() []byte { return pbkdf2SHA256("p") }),
		)
		It("Should skip a cleared hash without an error", func(ctx SpecContext) {
			name := uuid.New().String()
			createHash(ctx, ownDB, owner(), name, argon2idHash(8, 1))
			createCleared(ctx, ownDB, owner(), uuid.New().String())
			Expect(ownSvc.Unapproved(ctx, ownDB)).To(ConsistOf(name))
		})
		It("Should skip a record it cannot decrypt and name the others", func(
			ctx SpecContext,
		) {
			name := uuid.New().String()
			createHash(ctx, ownDB, owner(), name, argon2idHash(8, 1))
			Expect(gorp.WrapWriter[password.Key, *password.Password](ownDB).Set(
				ctx,
				&password.Password{
					Key:      uuid.New(),
					Subject:  owner(),
					Username: "unreadable",
					Hash:     []byte("not sealed"),
				},
			)).To(Succeed())
			names, err := ownSvc.Unapproved(ctx, ownDB)
			Expect(err).To(MatchError(ContainSubstring("decrypt the stored hash")))
			Expect(names).To(ContainElement(name))
			Expect(names).ToNot(ContainElement("unreadable"))
		})
		It("Should not name a user that the service hashed", func(ctx SpecContext) {
			ownUsers := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[user.Key, *user.User]{
					DB:   ownDB,
					Name: string(resource.TypeUser),
				},
			))
			u := user.User{Key: uuid.New(), Name: "subject"}
			Expect(ownUsers.NewCreate().Entry(&u).Exec(ctx, ownDB)).To(Succeed())
			name := uuid.New().String()
			Expect(ownDB.WithTx(ctx, func(tx gorp.Tx) error {
				return ownSvc.NewWriter(tx).
					Set(ctx, u.ResourceID(), name, hash(ctx, ownSvc, "synnax-password"))
			})).To(Succeed())
			Expect(ownSvc.Unapproved(ctx, ownDB)).ToNot(ContainElement(name))
		})
	})
	Describe("Subject", func() {
		It("Should delete the password when the subject is deleted", func(
			ctx SpecContext,
		) {
			deleteSubject(ctx, alice)
			Expect(svc.Authenticate(ctx, proof(username, "synnax-password"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
	})
})

var _ = Describe("Hash slots", func() {
	var (
		svc      *password.Service
		changing *changingAEAD
		holder   string
		known    string
	)
	BeforeEach(func(ctx SpecContext) {
		changing = &changingAEAD{AEAD: aead}
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:              changing,
			DB:                  db,
			WeakHashes:          new(true),
			MaxConcurrentHashes: 1,
			HashWait:            50 * time.Millisecond,
		}))
		holder = uuid.New().String()
		createHash(ctx, db, subject(), holder, argon2idHash(8, 1))
		known = uuid.New().String()
		bob := subject()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, bob, known, hash(ctx, svc, "synnax-password"))
		})).To(Succeed())
	})
	DescribeTable(
		"Should fail while another check holds the only slot",
		func(
			ctx SpecContext,
			attempt func(context.Context) error,
			expected error,
		) {
			changing.change = func() {
				Expect(attempt(ctx)).To(MatchError(expected))
			}
			Expect(svc.Authenticate(ctx, proof(holder, "wrong"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(changing.change).To(BeNil())
			Expect(svc.Authenticate(ctx, proof("nobody", "p"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		},
		Entry(
			"with ErrBusy for a known username",
			func(ctx context.Context) error {
				_, err := svc.Authenticate(ctx, proof(known, "synnax-password"))
				return err
			},
			auth.ErrBusy,
		),
		Entry(
			"with ErrBusy for an unknown username",
			func(ctx context.Context) error {
				_, err := svc.Authenticate(ctx, proof("nobody", "p"))
				return err
			},
			auth.ErrBusy,
		),
		Entry(
			"with ErrBusy for a proof before a new hash",
			func(ctx context.Context) error {
				creds := auth.PasswordProof{
					Username: known,
					Password: "synnax-password",
				}
				_, err := svc.HashProven(ctx, creds, "the-new-password")
				return err
			},
			auth.ErrBusy,
		),
		Entry(
			"with ErrBusy for a new hash",
			func(ctx context.Context) error {
				_, err := svc.Hash(ctx, "the-new-password")
				return err
			},
			auth.ErrBusy,
		),
		Entry(
			"with the context error for a queued hash when the context ends",
			func(ctx context.Context) error {
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				_, err := svc.HashQueued(cancelled, "the-new-password")
				return err
			},
			context.Canceled,
		),
		Entry(
			"with the limit for a queued hash of a password that breaks it",
			func(ctx context.Context) error {
				_, err := svc.HashQueued(ctx, "short")
				return err
			},
			validate.ErrValidation,
		),
		Entry(
			"with the limit for a new password that breaks it",
			func(ctx context.Context) error {
				_, err := svc.Hash(ctx, "short")
				return err
			},
			validate.ErrValidation,
		),
		Entry(
			"with the limit for a proof before a new password that breaks it",
			func(ctx context.Context) error {
				creds := auth.PasswordProof{
					Username: known,
					Password: "synnax-password",
				}
				_, err := svc.HashProven(ctx, creds, "short")
				return err
			},
			validate.ErrValidation,
		),
		Entry(
			"with the context error when the context ends first",
			func(ctx context.Context) error {
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				_, err := svc.Authenticate(cancelled, proof(known, "synnax-password"))
				return err
			},
			context.Canceled,
		),
	)
	It("Should check and upgrade a hash with one slot", func(ctx SpecContext) {
		alice := subject()
		name := uuid.New().String()
		createHash(ctx, db, alice, name, pbkdf2SHA256("p"))
		Expect(MustSucceed(svc.Authenticate(ctx, proof(name, "p"))).Subject).
			To(Equal(alice))
		Expect(storedHash(ctx, svc, alice)).To(HavePrefix("$pbkdf2-sha512$"))
	})
})

// blockingAEAD reports each Open to entered, then holds it until release closes.
type blockingAEAD struct {
	cipher.AEAD
	entered chan struct{}
	release chan struct{}
}

func (a blockingAEAD) Open(dst, nonce, ciphertext, data []byte) ([]byte, error) {
	a.entered <- struct{}{}
	<-a.release
	return a.AEAD.Open(dst, nonce, ciphertext, data)
}

var _ = Describe("Default hash slots", func() {
	It("Should leave half of the CPUs free, with at least one slot", func(
		ctx SpecContext,
	) {
		cpus := runtime.GOMAXPROCS(0)
		slots := max(1, cpus/2)
		blocking := blockingAEAD{
			AEAD:    aead,
			entered: make(chan struct{}, cpus),
			release: make(chan struct{}),
		}
		svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     blocking,
			DB:         db,
			WeakHashes: new(true),
			HashWait:   time.Millisecond,
		}))
		name := uuid.New().String()
		createHash(ctx, db, subject(), name, argon2idHash(8, 1))
		results := make(chan error, cpus)
		for range cpus {
			go func() {
				defer GinkgoRecover()
				_, err := svc.Authenticate(ctx, proof(name, "wrong"))
				results <- err
			}()
		}
		for range cpus - slots {
			Eventually(results).Should(Receive(MatchError(auth.ErrBusy)))
		}
		Eventually(blocking.entered).Should(HaveLen(slots))
		close(blocking.release)
		for range slots {
			Eventually(results).Should(Receive(MatchError(auth.ErrInvalidCredentials)))
		}
	})
})

// waitingIn returns the goroutines that wait in a select of fn, a function of the
// password package. A goroutine is in the line of each channel of a select before its
// state says that it waits.
func waitingIn(fn string) []gleak.Goroutine {
	const pkg = "github.com/synnaxlabs/synnax/pkg/service/auth/password."
	return lo.Filter(gleak.Goroutines(), func(g gleak.Goroutine, _ int) bool {
		return g.TopFunction == pkg+fn && strings.HasPrefix(g.State, "select")
	})
}

var _ = Describe("Queued hashes", func() {
	var (
		blocking blockingAEAD
		svc      *password.Service
		name     string
		logins   chan error
		hashes   chan error
	)
	login := func(ctx context.Context) {
		go func() {
			defer GinkgoRecover()
			_, err := svc.Authenticate(ctx, proof(name, "synnax-password"))
			logins <- err
		}()
	}
	open := func(ctx context.Context, wait time.Duration) {
		GinkgoHelper()
		blocking = blockingAEAD{
			AEAD:    aead,
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:              blocking,
			DB:                  db,
			WeakHashes:          new(true),
			MaxConcurrentHashes: 1,
			HashWait:            wait,
		}))
		name = uuid.New().String()
		alice := subject()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, alice, name, hash(ctx, svc, "synnax-password"))
		})).To(Succeed())
		logins, hashes = make(chan error, 2), make(chan error, 20)
	}
	hashAll := func(ctx context.Context) {
		for range cap(hashes) {
			go func() {
				defer GinkgoRecover()
				_, err := svc.HashQueued(ctx, "the-new-password")
				hashes <- err
			}()
		}
	}
	It("Should wait longer than a login does", func(ctx SpecContext) {
		open(ctx, time.Millisecond)
		login(ctx)
		Eventually(blocking.entered).Should(Receive())
		hashAll(ctx)
		login(ctx)
		Eventually(logins).Should(Receive(MatchError(auth.ErrBusy)))
		Expect(hashes).To(BeEmpty())
		close(blocking.release)
		Eventually(logins).Should(Receive(BeNil()))
		for range cap(hashes) {
			Eventually(hashes).Should(Receive(BeNil()))
		}
	})
	It("Should let a login pass the hashes that wait", func(ctx SpecContext) {
		open(ctx, time.Hour)
		login(ctx)
		Eventually(blocking.entered).Should(Receive())
		hashAll(ctx)
		// One hash waits for the slot, and the others wait for their turn.
		Eventually(waitingIn).WithArguments("enter").Should(HaveLen(cap(hashes)))
		login(ctx)
		Eventually(waitingIn).WithArguments("(*Service).acquire").Should(HaveLen(1))
		blocking.release <- struct{}{}
		Eventually(logins).Should(Receive(BeNil()))
		Eventually(blocking.entered).Should(Receive())
		Expect(len(hashes)).To(BeNumerically("<=", 1))
		close(blocking.release)
		Eventually(logins).Should(Receive(BeNil()))
		for range cap(hashes) {
			Eventually(hashes).Should(Receive(BeNil()))
		}
	})
})

var _ = Describe("Hash wait", func() {
	It(
		"Should return the context error when the context ended and the wait expired",
		func(ctx SpecContext) {
			changing := &changingAEAD{AEAD: aead}
			svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				Cipher:              changing,
				DB:                  db,
				WeakHashes:          new(true),
				MaxConcurrentHashes: 1,
				HashWait:            time.Nanosecond,
			}))
			holder := uuid.New().String()
			createHash(ctx, db, subject(), holder, argon2idHash(8, 1))
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			changing.change = func() {
				// The ended context and the expired wait are both ready, and the
				// wait picks one at random, so the attempt repeats.
				for range 100 {
					Expect(svc.Authenticate(cancelled, proof("nobody", "p"))).Error().
						To(MatchError(context.Canceled))
				}
			}
			Expect(svc.Authenticate(ctx, proof(holder, "wrong"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(changing.change).To(BeNil())
		},
	)
})

var _ = Describe("Hash strength", func() {
	DescribeTable(
		"Should store the parameters of each new hash",
		func(ctx SpecContext, fips bool, weak *bool, params string) {
			svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				Cipher:     aead,
				DB:         db,
				FIPS:       new(fips),
				WeakHashes: weak,
			}))
			alice := subject()
			name := uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, alice, name, hash(ctx, svc, "synnax-password"))
			})).To(Succeed())
			parts := strings.Split(string(storedHash(ctx, svc, alice)), "$")
			Expect(parts[len(parts)-3]).To(Equal(params))
			Expect(
				MustSucceed(
					svc.Authenticate(ctx, proof(name, "synnax-password")),
				).Subject,
			).
				To(Equal(alice))
		},
		Entry("PBKDF2 at the OWASP iteration count", false, nil, "i=220000"),
		Entry("PBKDF2 at the OWASP iteration count with FIPS", true, nil, "i=220000"),
		Entry("weak PBKDF2", false, new(true), "i=1"),
		Entry("weak PBKDF2 with FIPS", true, new(true), "i=1"),
	)
})

var _ = Describe("Weak hashes", func() {
	// set stores the password p for a new subject with a service that cfg configures,
	// then closes the service, since only one service can open the table of db.
	set := func(
		ctx context.Context,
		cfg password.ServiceConfig,
	) (resource.ID, string) {
		GinkgoHelper()
		cfg.DB = db
		cfg.Cipher = aead
		svc := MustSucceed(password.OpenService(ctx, cfg))
		alice := subject()
		name := uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, alice, name, hash(ctx, svc, "synnax-password"))
		})).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		return alice, name
	}

	DescribeTable(
		"Should store a weak hash again at the current parameters",
		func(ctx SpecContext, fips bool, params string) {
			alice, name := set(ctx, password.ServiceConfig{
				FIPS:       new(fips),
				WeakHashes: new(true),
			})
			svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				Cipher: aead,
				DB:     db,
				FIPS:   new(fips),
			}))
			MustSucceed(svc.Authenticate(ctx, proof(name, "synnax-password")))
			parts := strings.Split(string(storedHash(ctx, svc, alice)), "$")
			Expect(parts[len(parts)-3]).To(Equal(params))
		},
		Entry("without FIPS", false, "i=220000"),
		Entry("with FIPS", true, "i=220000"),
	)

	DescribeTable(
		"Should store a hash at the earlier iteration count again at the current one",
		func(ctx SpecContext, fips bool) {
			svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				DB:     db,
				Cipher: aead,
				FIPS:   new(fips),
			}))
			alice := subject()
			name := uuid.New().String()
			createHash(ctx, db, alice, name, pbkdf2SHA512(210_000))
			MustSucceed(svc.Authenticate(ctx, proof(name, "p")))
			Expect(storedHash(ctx, svc, alice)).
				To(HavePrefix("$pbkdf2-sha512$i=220000$"))
		},
		Entry("without FIPS", false),
		Entry("with FIPS", true),
	)

	It("Should keep a hash that takes more work than a current one", func(
		ctx SpecContext,
	) {
		alice, name := set(ctx, password.ServiceConfig{})
		weak := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     aead,
			DB:         db,
			WeakHashes: new(true),
		}))
		stored := storedHash(ctx, weak, alice)
		MustSucceed(weak.Authenticate(ctx, proof(name, "synnax-password")))
		Expect(storedHash(ctx, weak, alice)).To(Equal(stored))
	})
})

var _ = Describe("Hash upgrade", func() {
	var (
		svc   *password.Service
		alice resource.ID
		name  string
		old   []byte
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			DB:     db,
			Cipher: aead,
		}))
		alice = subject()
		name = uuid.New().String()
		old = argon2idHash(19*1024, 2)
		createHash(ctx, db, alice, name, old)
	})
	It("Should store an Argon2id password again with PBKDF2 at the next login", func(
		ctx SpecContext,
	) {
		Expect(MustSucceed(svc.Authenticate(ctx, proof(name, "p"))).Subject).
			To(Equal(alice))
		stored := storedHash(ctx, svc, alice)
		Expect(stored).To(HavePrefix("$pbkdf2-sha512$i=220000$"))
		MustSucceed(svc.Authenticate(ctx, proof(name, "p")))
		Expect(storedHash(ctx, svc, alice)).To(Equal(stored))
		Expect(svc.Authenticate(ctx, proof(name, "wrong"))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
	})
	It("Should keep the Argon2id hash after a wrong password", func(ctx SpecContext) {
		Expect(svc.Authenticate(ctx, proof(name, "wrong"))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
		Expect(storedHash(ctx, svc, alice)).To(Equal(old))
	})
})

var _ = Describe("Service with FIPS", func() {
	var (
		svc  *password.Service
		logs *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		var ins alamos.Instrumentation
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Instrumentation: ins,
			Cipher:          aead,
			DB:              db,
			FIPS:            new(true),
			WeakHashes:      new(true),
		}))
	})
	It("Should hash new passwords with PBKDF2 and HMAC-SHA-512", func(ctx SpecContext) {
		alice := subject()
		name := uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, alice, name, hash(ctx, svc, "synnax-password"))
		})).To(Succeed())
		stored := storedHash(ctx, svc, alice)
		Expect(stored).To(HavePrefix("$pbkdf2-sha512$"))
		parts := strings.Split(string(stored), "$")
		key := MustSucceed(base64.RawStdEncoding.DecodeString(parts[len(parts)-1]))
		Expect(key).To(HaveLen(sha512.Size))
		Expect(
			MustSucceed(svc.Authenticate(ctx, proof(name, "synnax-password"))).Subject,
		).
			To(Equal(alice))
		Expect(svc.Authenticate(ctx, proof(name, "wrong"))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
	})
	Describe("With a PBKDF2 hash with HMAC-SHA-256", func() {
		var (
			alice resource.ID
			name  string
			old   []byte
		)
		BeforeEach(func(ctx SpecContext) {
			alice = subject()
			name = uuid.New().String()
			old = pbkdf2SHA256("secret")
			createHash(ctx, db, alice, name, old)
		})
		It("Should accept the password and store it with HMAC-SHA-512", func(
			ctx SpecContext,
		) {
			Expect(MustSucceed(svc.Authenticate(ctx, proof(name, "secret"))).Subject).
				To(Equal(alice))
			Expect(storedHash(ctx, svc, alice)).To(HavePrefix("$pbkdf2-sha512$"))
			MustSucceed(svc.Authenticate(ctx, proof(name, "secret")))
		})
		It("Should reject a wrong password and keep the hash", func(ctx SpecContext) {
			Expect(svc.Authenticate(ctx, proof(name, "wrong"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(storedHash(ctx, svc, alice)).To(Equal(old))
		})
	})
	DescribeTable("Should refuse an old hash as it refuses an unknown username",
		func(ctx SpecContext, stored func() []byte) {
			name := uuid.New().String()
			createHash(ctx, db, subject(), name, stored())
			// The text and not only the kind of the error must be the same.
			same := SatisfyAll(
				MatchError(auth.ErrInvalidCredentials),
				MatchError(auth.ErrInvalidCredentials.Error()),
			)
			Expect(svc.Authenticate(ctx, proof("nobody", "p"))).Error().To(same)
			Expect(logs.Len()).To(BeZero())
			Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().To(same)
			Expect(logs.All()).To(ConsistOf(SatisfyAll(
				HaveField("Message", ContainSubstring("FIPS mode does not accept")),
				WithTransform(
					observer.LoggedEntry.ContextMap,
					HaveKeyWithValue("username", name),
				),
			)))
		},
		Entry("bcrypt", func() []byte {
			return MustSucceed(
				bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost),
			)
		}),
		Entry("Argon2id", func() []byte { return argon2idHash(8, 1) }),
	)
})

var _ = Describe("Hash encryption", func() {
	DescribeTable(
		"Should encrypt each hash an earlier Core stored and store it again as PBKDF2",
		func(ctx SpecContext, hash []byte) {
			oldDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(oldDB.Run)
			oldUsers := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[user.Key, *user.User]{
					DB:   oldDB,
					Name: string(resource.TypeUser),
				},
			))
			u := user.User{Key: uuid.New(), Name: "old"}
			Expect(oldUsers.NewCreate().Entry(&u).Exec(ctx, oldDB)).To(Succeed())
			p := password.Password{
				Key:      uuid.New(),
				Subject:  u.ResourceID(),
				Username: "old",
				Hash:     hash,
			}
			Expect(gorp.WrapWriter[password.Key, *password.Password](oldDB).
				Set(ctx, &p)).To(Succeed())
			svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
				DB:         oldDB,
				Cipher:     aead,
				WeakHashes: new(true),
			}))
			var migrated password.Password
			Expect(svc.NewRetrieve().Where(password.MatchKeys(p.Key)).
				Entry(&migrated).Exec(ctx, oldDB)).To(Succeed())
			Expect(open(migrated)).To(Equal(hash))
			MustSucceed(svc.Authenticate(ctx, proof("old", "p")))
			Expect(svc.NewRetrieve().Where(password.MatchKeys(p.Key)).
				Entry(&migrated).Exec(ctx, oldDB)).To(Succeed())
			Expect(open(migrated)).To(HavePrefix("$pbkdf2-sha512$"))
			MustSucceed(svc.Authenticate(ctx, proof("old", "p")))
			Expect(svc.Authenticate(ctx, proof("old", "wrong"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		},
		Entry("Argon2id", argon2idHash(8, 1)),
		Entry(
			"bcrypt",
			MustSucceed(bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost)),
		),
		Entry("PBKDF2", pbkdf2SHA256("p")),
	)
	It("Should fail to check a hash encrypted under another key", func(
		ctx SpecContext,
	) {
		svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			DB:         db,
			Cipher:     aead,
			WeakHashes: new(true),
		}))
		name := uuid.New().String()
		key := uuid.New()
		other := secrettestutil.NewCipher()
		Expect(gorp.WrapWriter[password.Key, *password.Password](db).Set(
			ctx,
			&password.Password{
				Key:      key,
				Subject:  subject(),
				Username: name,
				Hash:     other.Seal(nil, nil, argon2idHash(8, 1), key[:]),
			},
		)).To(Succeed())
		Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().To(SatisfyAll(
			MatchError(ContainSubstring("decrypt the stored hash")),
			Not(MatchError(auth.ErrInvalidCredentials)),
		))
	})
})

// changingAEAD runs change before the first Open, the step of a login that comes after
// it reads the stored password and before it stores the password again. The login
// holds its hash slot while change runs.
type changingAEAD struct {
	cipher.AEAD
	change func()
}

func (a *changingAEAD) Open(dst, nonce, ciphertext, data []byte) ([]byte, error) {
	if a.change != nil {
		change := a.change
		a.change = nil
		change()
	}
	return a.AEAD.Open(dst, nonce, ciphertext, data)
}

var _ = Describe("Rehash", func() {
	It("Should not overwrite a password that changed during the login", func(
		ctx SpecContext,
	) {
		alice := subject()
		name := uuid.New().String()
		old := MustSucceed(bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost))
		changing := &changingAEAD{AEAD: aead}
		svc := MustOpen(password.OpenService(ctx, password.ServiceConfig{
			DB:         db,
			Cipher:     changing,
			WeakHashes: new(true),
		}))
		createHash(ctx, db, alice, name, old)
		// the login can hold the only hash slot while change runs
		changed := hash(ctx, svc, "changed-password")
		changing.change = func() {
			defer GinkgoRecover()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetHash(ctx, alice, changed)
			})).To(Succeed())
		}
		MustSucceed(svc.Authenticate(ctx, proof(name, "p")))
		Expect(changing.change).To(BeNil())
		Expect(svc.Authenticate(ctx, proof(name, "p"))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
		MustSucceed(svc.Authenticate(ctx, proof(name, "changed-password")))
	})
})
