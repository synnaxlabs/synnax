// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package license_test

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/pbkdf2"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	licensetestutil "github.com/synnaxlabs/synnax/pkg/service/license/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap/zapcore"
	"golang.org/x/crypto/argon2"
)

const keyID = "test"

var (
	now = time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)
	day = 24 * time.Hour
)

// pausedDB holds the first armed scan after it takes its snapshot, until resume closes.
type pausedDB struct {
	kv.DB
	armed  atomic.Bool
	paused chan struct{}
	resume chan struct{}
}

func (p *pausedDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	iter, err := p.DB.OpenIterator(opts)
	if p.armed.CompareAndSwap(true, false) {
		close(p.paused)
		<-p.resume
	}
	if err != nil {
		return nil, err
	}
	return iter, nil
}

var errFault = errors.New("fault")

// legacyKey is where Cores before signed license keys stored a numeric key.
var legacyKey = []byte("bGljZW5zZUtleQ==")

type faultyCloser struct{}

func (faultyCloser) Close() error { return errFault }

type faultyIterator struct{ kv.Iterator }

func (i faultyIterator) Close() error { return errors.Combine(i.Iterator.Close(), errFault) }

// faultyDB fails the step that fault names when the service removes numeric keys.
type faultyDB struct {
	kv.DB
	fault string
}

func (f *faultyDB) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	value, closer, err := f.DB.Get(key, opts...)
	if !bytes.Equal(key, legacyKey) {
		return value, closer, err
	}
	switch f.fault {
	case "get":
		return nil, nil, errors.Combine(closer.Close(), errFault)
	case "release":
		return value, faultyCloser{}, errors.Combine(err, closer.Close())
	}
	return value, closer, err
}

func (f *faultyDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	switch f.fault {
	case "iterate":
		return nil, errFault
	case "close":
		iter, err := f.DB.OpenIterator(opts)
		if err != nil {
			return nil, err
		}
		return faultyIterator{Iterator: iter}, nil
	}
	return f.DB.OpenIterator(opts)
}

func (f *faultyDB) Delete(ctx context.Context, key []byte) error {
	if f.fault == "delete" {
		return errFault
	}
	return f.DB.Delete(ctx, key)
}

// numericKey is an unsigned numeric license key.
const numericKey = "885508-64317384-0400500005"

func seconds(t time.Time) *uint32 { return new(uint32(t.Unix())) }

func newLicense() license.License {
	return license.License{
		Jti:               uuid.New(),
		Iat:               uint32(now.Add(-day).Unix()),
		Exp:               seconds(now.Add(30 * day)),
		ClaimsVersion:     1,
		Organization:      uuid.New(),
		Edition:           license.EditionEnterprise,
		FingerprintScheme: 1,
		Machines:          1,
	}
}

var _ = Describe("License", func() {
	var (
		db      kv.DB
		private *mldsa.PrivateKey
		anchors license.Anchors
		cfg     license.ServiceConfig
	)
	sign := func(lic license.License) string {
		GinkgoHelper()
		return licensetestutil.Sign(private, keyID, lic)
	}
	// store writes lic the way Activate does, bypassing its checks.
	store := func(ctx SpecContext, lic license.License) {
		GinkgoHelper()
		key := append([]byte("license/"), lic.Jti.String()...)
		Expect(db.Set(ctx, key, []byte(sign(lic)))).To(Succeed())
	}
	// announcements collects every key svc announces a change under.
	announcements := func(svc *license.Service) <-chan string {
		GinkgoHelper()
		keys := make(chan string, 10)
		DeferCleanup(svc.OnChange(func(_ context.Context, key string) { keys <- key }))
		return keys
	}
	open := func(ctx SpecContext, cfgs ...license.ServiceConfig) *license.Service {
		GinkgoHelper()
		return MustOpen(license.OpenService(ctx, append(
			[]license.ServiceConfig{cfg}, cfgs...,
		)...))
	}
	BeforeEach(func() {
		db = DeferClose(memkv.New())
		private = MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
		anchors = license.Anchors{keyID: private.PublicKey()}
		cfg = license.ServiceConfig{
			DB:      db,
			Anchors: anchors,
			Version: "0.60.1",
			Now:     func() time.Time { return now },
		}
	})

	Describe("ServiceConfig", func() {
		DescribeTable(
			"should reject a missing field",
			func(field string, unset func(c *license.ServiceConfig)) {
				c := cfg
				c.CheckInterval = time.Hour
				c.WarningTime = time.Hour
				c.Grace = time.Hour
				c.Rollback = time.Hour
				c.Loopback = new(false)
				unset(&c)
				Expect(c.Validate()).To(MatchError(ContainSubstring(field)))
			},
			Entry("db", "db", func(c *license.ServiceConfig) { c.DB = nil }),
			Entry("anchors", "anchors", func(c *license.ServiceConfig) {
				c.Anchors = nil
			}),
			Entry("now", "now", func(c *license.ServiceConfig) { c.Now = nil }),
			Entry("check interval", "check_interval",
				func(c *license.ServiceConfig) { c.CheckInterval = 0 }),
			Entry("warning time", "warning_time",
				func(c *license.ServiceConfig) { c.WarningTime = 0 }),
			Entry(
				"grace",
				"grace",
				func(c *license.ServiceConfig) { c.Grace = 0 },
			),
			Entry("rollback", "rollback",
				func(c *license.ServiceConfig) { c.Rollback = 0 }),
			Entry("loopback", "loopback",
				func(c *license.ServiceConfig) { c.Loopback = nil }),
		)
		It("should keep the values the override leaves zero", func() {
			base := license.ServiceConfig{Grace: time.Hour, Rollback: time.Minute}
			c := base.Override(cfg)
			Expect(c.Grace).To(Equal(time.Hour))
			Expect(c.Rollback).To(Equal(time.Minute))
		})
	})

	Describe("Verify", func() {
		It("should return the license a valid license key carries", func() {
			lic := newLicense()
			Expect(license.Verify(anchors, sign(lic))).To(Equal(lic))
		})
		It("should reject an unknown key", func() {
			Expect(license.Verify(
				license.Anchors{"other": anchors[keyID]}, sign(newLicense()),
			)).Error().To(And(
				MatchError(license.ErrInvalid),
				MatchError(ContainSubstring(`unknown key "test"`)),
			))
		})
		It("should reject a license key signed under another algorithm", func() {
			parts := strings.Split(sign(newLicense()), ".")
			parts[0] = base64.RawURLEncoding.EncodeToString(
				[]byte(`{"alg":"EdDSA","typ":"JWT","kid":"test"}`),
			)
			Expect(license.Verify(anchors, strings.Join(parts, "."))).Error().To(And(
				MatchError(license.ErrInvalid),
				MatchError(ContainSubstring(`unsupported algorithm "EdDSA"`)),
			))
		})
		DescribeTable(
			"should verify a license key signed with each supported algorithm",
			func(params mldsa.Parameters) {
				key := MustSucceed(mldsa.GenerateKey(params))
				lic := newLicense()
				s := licensetestutil.Sign(key, keyID, lic)
				header := MustSucceed(base64.RawURLEncoding.DecodeString(
					strings.Split(s, ".")[0],
				))
				Expect(string(header)).To(ContainSubstring(
					`"alg":"` + params.String() + `"`,
				))
				Expect(license.Verify(
					license.Anchors{keyID: key.PublicKey()}, s,
				)).To(Equal(lic))
			},
			Entry("ML-DSA-44", mldsa.MLDSA44()),
			Entry("ML-DSA-87", mldsa.MLDSA87()),
		)
		DescribeTable(
			"should reject a license key whose claims changed after signing",
			func(params mldsa.Parameters) {
				key := MustSucceed(mldsa.GenerateKey(params))
				lic := newLicense()
				signed := licensetestutil.Sign(key, keyID, lic)
				parts := strings.Split(signed, ".")
				lic.Machines = 9
				parts[1] = base64.RawURLEncoding.EncodeToString(
					MustSucceed(json.Marshal(lic)),
				)
				Expect(license.Verify(
					license.Anchors{keyID: key.PublicKey()},
					strings.Join(parts, "."),
				)).Error().To(MatchError(license.ErrInvalid))
			},
			Entry("ML-DSA-44", mldsa.MLDSA44()),
			Entry("ML-DSA-87", mldsa.MLDSA87()),
		)
		It(
			"should reject an ML-DSA-87 license key with an ML-DSA-44 signature",
			func() {
				key44 := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
				key87 := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
				parts := strings.Split(
					licensetestutil.Sign(key44, keyID, newLicense()),
					".",
				)
				parts[0] = base64.RawURLEncoding.EncodeToString(
					[]byte(`{"alg":"ML-DSA-87","typ":"JWT","kid":"test"}`),
				)
				input := parts[0] + "." + parts[1]
				parts[2] = base64.RawURLEncoding.EncodeToString(
					MustSucceed(key44.Sign(nil, []byte(input), nil)),
				)
				Expect(license.Verify(
					license.Anchors{keyID: key87.PublicKey()},
					strings.Join(parts, "."),
				)).Error().To(MatchError(license.ErrInvalid))
			},
		)
		It("should reject a header algorithm that differs from its key", func() {
			key44 := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
			key87 := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
			s := licensetestutil.Sign(key44, keyID, newLicense())
			Expect(license.Verify(
				license.Anchors{keyID: key87.PublicKey()}, s,
			)).Error().To(And(
				MatchError(license.ErrInvalid),
				MatchError(ContainSubstring(
					`key "test" verifies ML-DSA-87, not ML-DSA-44`,
				)),
			))
		})
		It("should reject a license key signed with ML-DSA-65", func() {
			key := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA65()))
			s := licensetestutil.Sign(key, keyID, newLicense())
			Expect(license.Verify(
				license.Anchors{keyID: key.PublicKey()}, s,
			)).Error().To(MatchError(
				ContainSubstring(`unsupported algorithm "ML-DSA-65"`),
			))
		})
		It("should reject a license key whose claims changed after signing", func() {
			lic := newLicense()
			parts := strings.Split(sign(lic), ".")
			lic.Channels = 1000
			parts[1] = base64.RawURLEncoding.EncodeToString(
				MustSucceed(json.Marshal(lic)),
			)
			Expect(license.Verify(anchors, strings.Join(parts, "."))).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should reject a license key without three parts", func() {
			Expect(license.Verify(anchors, "a.b")).Error().To(And(
				MatchError(license.ErrInvalid),
				MatchError(ContainSubstring("a license key has three parts")),
			))
		})
		It("should reject a license key signed by another key", func() {
			other := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
			s := licensetestutil.Sign(other, keyID, newLicense())
			Expect(license.Verify(anchors, s)).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should reject garbage", func() {
			Expect(license.Verify(anchors, "not a license key")).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should reject an unsupported claim set version", func() {
			lic := newLicense()
			lic.ClaimsVersion = 2
			Expect(license.Verify(anchors, sign(lic))).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should refuse a license key with an unknown edition", func() {
			lic := newLicense()
			lic.Edition = "x"
			Expect(license.Verify(anchors, sign(lic))).Error().To(And(
				MatchError(license.ErrInvalid),
				MatchError(ContainSubstring("invalid edition: x")),
			))
		})
		It(
			"should accept a license key requiring every claim the license carries",
			func() {
				lic := newLicense()
				for f := range reflect.TypeFor[license.License]().Fields() {
					tag := f.Tag.Get("json")
					lic.Required = append(lic.Required, strings.Split(tag, ",")[0])
				}
				Expect(license.Verify(anchors, sign(lic))).To(Equal(lic))
			},
		)
		It(
			"should refuse a license key requiring a claim this Core does not know",
			func() {
				lic := newLicense()
				lic.Required = []string{"channels", "seats"}
				Expect(license.Verify(anchors, sign(lic))).Error().To(And(
					MatchError(license.ErrInvalid),
					MatchError(ContainSubstring("understands seats")),
				))
			},
		)
	})

	Describe("Fingerprint", func() {
		fingerprint := license.Fingerprint{"aaaa", "bbbb", "2:cccc"}
		DescribeTable(
			"Covers",
			func(scheme uint8, hashes []string, expected bool) {
				Expect(fingerprint.Covers(scheme, hashes)).To(Equal(expected))
			},
			Entry("unbound", uint8(1), nil, true),
			Entry(
				"one hash of this fingerprint",
				uint8(1),
				[]string{"0000", "bbbb"},
				true,
			),
			Entry("other machines only", uint8(1), []string{"0000"}, false),
			Entry("a scheme 2 hash", uint8(2), []string{"0000", "cccc"}, true),
			Entry("a scheme 1 hash under scheme 2", uint8(2), []string{"aaaa"}, false),
			Entry("a scheme 2 hash under scheme 1", uint8(1), []string{"cccc"}, false),
			Entry("an unknown scheme", uint8(3), []string{"cccc"}, false),
			Entry(
				"unbound license with an unknown scheme is covered",
				uint8(3),
				nil,
				true,
			),
		)

		Describe("ActivationURL", func() {
			It("Should open the portal with the fingerprint and the name", func() {
				u := MustSucceed(url.Parse(fingerprint.ActivationURL("stand 3")))
				Expect(u.Scheme + "://" + u.Host + u.Path).To(Equal(
					"https://portal.synnaxlabs.com/licenses/activate",
				))
				Expect(u.Query()).To(Equal(url.Values{
					"fingerprint": {"aaaa,bbbb,2:cccc"},
					"name":        {"stand 3"},
				}))
			})

			It("Should leave out an empty name", func() {
				u := MustSucceed(url.Parse(fingerprint.ActivationURL("")))
				Expect(u.Query()).To(Equal(url.Values{
					"fingerprint": {"aaaa,bbbb,2:cccc"},
				}))
			})
		})
	})

	Describe("Open", func() {
		It("should open missing when nothing is stored", func(ctx SpecContext) {
			svc := open(ctx)
			info := svc.Retrieve()
			Expect(info.State).To(Equal(license.StateMissing))
			Expect(info.License).To(BeNil())
			Expect(svc.Check()).To(MatchError(license.ErrMissing))
			Expect(svc.CheckChannelLimit(1000)).To(Succeed())
		})
		It(
			"should accept a license key on open and load it on the next",
			func(ctx SpecContext) {
				lic := newLicense()
				svc := open(ctx, license.ServiceConfig{Key: sign(lic)})
				Expect(svc.Retrieve().State).To(Equal(license.StateOk))
				Expect(svc.Close()).To(Succeed())
				svc = open(ctx)
				info := svc.Retrieve()
				Expect(info.State).To(Equal(license.StateOk))
				Expect(*info.License).To(Equal(lic))
				Expect(svc.Check()).To(Succeed())
			},
		)
		It(
			"should open missing on a license key that does not verify",
			func(ctx SpecContext) {
				svc := open(ctx, license.ServiceConfig{Key: "garbage"})
				Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
				Expect(svc.Check()).To(MatchError(license.ErrMissing))
			},
		)
		It(
			"should keep the stored license when the key passed on open is refused",
			func(ctx SpecContext) {
				lic := newLicense()
				store(ctx, lic)
				expired := newLicense()
				expired.Exp = seconds(now.Add(-100 * day))
				svc := open(ctx, license.ServiceConfig{Key: sign(expired)})
				info := svc.Retrieve()
				Expect(info.State).To(Equal(license.StateOk))
				Expect(*info.License).To(Equal(lic))
			},
		)
		DescribeTable(
			"should remove a numeric key an earlier Core stored",
			func(ctx SpecContext, key []byte) {
				Expect(db.Set(ctx, key, []byte(numericKey))).To(Succeed())
				store(ctx, newLicense())
				ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
				svc := open(ctx, license.ServiceConfig{
					Instrumentation: ins,
				})
				Expect(svc.Retrieve().State).To(Equal(license.StateOk))
				Expect(logs.All()).To(BeEmpty())
				Expect(db.Get(key)).Error().To(MatchError(query.ErrNotFound))
			},
			Entry(
				"at the key Cores used before signed keys",
				[]byte("bGljZW5zZUtleQ=="),
			),
			Entry(
				"under the license prefix",
				append([]byte("license/"), uuid.New().String()...),
			),
		)
		DescribeTable(
			"should fail to open when it cannot remove numeric keys",
			func(ctx SpecContext, fault string) {
				Expect(db.Set(ctx, legacyKey, []byte(numericKey))).To(Succeed())
				Expect(license.OpenService(ctx, cfg, license.ServiceConfig{
					DB: &faultyDB{DB: db, fault: fault},
				})).Error().To(MatchError(errFault))
			},
			Entry("on a failed read", "get"),
			Entry("on a failed release of the read", "release"),
			Entry("on a failed scan", "iterate"),
			Entry("on a failed close of the scan", "close"),
			Entry("on a failed delete", "delete"),
		)
		It("should prefer a covering entry over an expired one", func(ctx SpecContext) {
			expired := newLicense()
			expired.Exp = seconds(now.Add(-100 * day))
			expired.Iat = uint32(now.Unix())
			store(ctx, newLicense())
			store(ctx, expired)
			Expect(open(ctx).Retrieve().State).To(Equal(license.StateOk))
		})
		It("should prefer the most recently issued entry", func(ctx SpecContext) {
			older, newer := newLicense(), newLicense()
			older.Jti, newer.Jti = uuid.UUID{}, uuid.Max()
			older.Channels, newer.Channels = 100, 500
			newer.Iat = uint32(now.Unix())
			store(ctx, older)
			store(ctx, newer)
			Expect(open(ctx).Retrieve().License.Channels).To(BeEquivalentTo(500))
		})
		It(
			"should skip a stored entry issued for another machine",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Fingerprints = []string{"0000"}
				store(ctx, lic)
				svc := open(ctx)
				Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
				Expect(svc.Check()).To(MatchError(license.ErrMissing))
			},
		)
		It(
			"should skip a stored entry that no longer verifies",
			func(ctx SpecContext) {
				store(ctx, newLicense())
				other := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
				svc := open(ctx, license.ServiceConfig{
					Anchors: license.Anchors{keyID: other.PublicKey()},
				})
				Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
				Expect(svc.Check()).To(MatchError(license.ErrMissing))
			},
		)
		It("should report a stored entry that no longer covers", func(ctx SpecContext) {
			lic := newLicense()
			svc := open(ctx, license.ServiceConfig{Key: sign(lic)})
			Expect(svc.Close()).To(Succeed())
			later := now.Add(60 * day)
			svc = open(ctx, license.ServiceConfig{
				Now: func() time.Time { return later },
			})
			Expect(svc.Retrieve().State).To(Equal(license.StateExpired))
			Expect(svc.Check()).To(MatchError(license.ErrExpired))
		})
		It(
			"should not cap channels while the license is expired",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Channels = 1
				store(ctx, lic)
				later := now.Add(60 * day)
				svc := open(ctx, license.ServiceConfig{
					Now: func() time.Time { return later },
				})
				Expect(svc.Retrieve().State).To(Equal(license.StateExpired))
				Expect(svc.CheckChannelLimit(1000)).To(Succeed())
			},
		)
		It(
			"should treat every entry as expired after a clock rollback",
			func(ctx SpecContext) {
				svc := open(ctx, license.ServiceConfig{Key: sign(newLicense())})
				Expect(svc.Close()).To(Succeed())
				earlier := now.Add(-2 * day)
				svc = open(ctx, license.ServiceConfig{
					Now: func() time.Time { return earlier },
				})
				info := svc.Retrieve()
				Expect(info.State).To(Equal(license.StateExpired))
				Expect(info.Warning).To(ContainSubstring("clock"))
			},
		)
		It("should tolerate a clock inside the rollback window", func(ctx SpecContext) {
			svc := open(ctx, license.ServiceConfig{Key: sign(newLicense())})
			Expect(svc.Close()).To(Succeed())
			earlier := now.Add(-time.Hour)
			svc = open(ctx, license.ServiceConfig{
				Now: func() time.Time { return earlier },
			})
			Expect(svc.Retrieve().State).To(Equal(license.StateOk))
		})
		It("should refuse to open over a corrupt clock mark", func(ctx SpecContext) {
			Expect(db.Set(ctx, []byte("highWater"), []byte{1, 2, 3})).To(Succeed())
			Expect(license.OpenService(ctx, cfg)).Error().To(MatchError(
				ContainSubstring("license clock mark has 3 bytes, want 8"),
			))
		})
	})

	Describe("Clock", func() {
		var (
			clock   atomic.Int64
			clocked license.ServiceConfig
		)
		BeforeEach(func() {
			clock.Store(now.UnixNano())
			clocked = license.ServiceConfig{
				Now:           func() time.Time { return time.Unix(0, clock.Load()) },
				CheckInterval: 10 * time.Millisecond,
			}
		})
		state := func(svc *license.Service) func() license.State {
			return func() license.State { return svc.Retrieve().State }
		}
		mark := func() func() int64 {
			return func() int64 {
				GinkgoHelper()
				raw, closer := MustSucceed2(db.Get([]byte("highWater")))
				Expect(closer.Close()).To(Succeed())
				return int64(binary.LittleEndian.Uint64(raw))
			}
		}
		It(
			"should recover once a clock that was behind catches up",
			func(ctx SpecContext) {
				svc := open(ctx, license.ServiceConfig{Key: sign(newLicense())})
				Expect(svc.Close()).To(Succeed())
				clock.Store(now.Add(-2 * day).UnixNano())
				svc = open(ctx, clocked)
				StartRun(svc.Run)
				Expect(svc.Retrieve().State).To(Equal(license.StateExpired))
				clock.Store(now.Add(time.Hour).UnixNano())
				Eventually(state(svc)).Should(Equal(license.StateOk))
				Expect(svc.Retrieve().Warning).To(BeEmpty())
			},
		)
		It(
			"should announce the license once a clock that was behind catches up",
			func(ctx SpecContext) {
				svc := open(ctx, license.ServiceConfig{Key: sign(newLicense())})
				Expect(svc.Close()).To(Succeed())
				clock.Store(now.Add(-2 * day).UnixNano())
				svc = open(ctx, clocked)
				StartRun(svc.Run)
				keys := announcements(svc)
				clock.Store(now.Add(time.Hour).UnixNano())
				Eventually(keys).Should(Receive(Equal(license.ResourceKey)))
			},
		)
		It("should never move the recorded time back", func(ctx SpecContext) {
			svc := open(ctx, clocked, license.ServiceConfig{Key: sign(newLicense())})
			stop := StartRun(svc.Run)
			Expect(mark()()).To(Equal(now.UnixNano()))
			clock.Store(now.Add(-2 * day).UnixNano())
			Consistently(mark()).
				WithTimeout(100 * time.Millisecond).
				Should(Equal(now.UnixNano()))
			stop()
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx, clocked)
			Expect(svc.Retrieve().State).To(Equal(license.StateExpired))
		})
		It(
			"should ignore the clock for a license without an expiry",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Exp = nil
				lic.MaxVersion = new("0.60")
				svc := open(ctx, license.ServiceConfig{Key: sign(lic)})
				Expect(svc.Close()).To(Succeed())
				clock.Store(now.Add(-2 * day).UnixNano())
				info := open(ctx, clocked).Retrieve()
				Expect(info.State).To(Equal(license.StateOk))
				Expect(info.Warning).To(BeEmpty())
			},
		)
		It(
			"should fall back to the version ceiling while the clock is behind",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.MaxVersion = new("0.60")
				svc := open(ctx, license.ServiceConfig{Key: sign(lic)})
				Expect(svc.Close()).To(Succeed())
				clock.Store(now.Add(-2 * day).UnixNano())
				info := open(ctx, clocked).Retrieve()
				Expect(info.State).To(Equal(license.StateOk))
				Expect(info.Warning).To(ContainSubstring("clock"))
			},
		)

		Context("When the license expires while the Core runs", func() {
			var (
				svc  *license.Service
				keys <-chan string
				exp  = now.Add(30 * day)
			)
			warning := func() string { return svc.Retrieve().Warning }
			// pass moves the clock to t and returns after a full check at t.
			pass := func(t time.Time) {
				GinkgoHelper()
				for _, next := range []time.Time{t, t.Add(time.Second)} {
					clock.Store(next.UnixNano())
					Eventually(mark()).Should(Equal(next.UnixNano()))
				}
			}
			run := func(ctx SpecContext, lic license.License) {
				GinkgoHelper()
				svc = open(ctx, clocked, license.ServiceConfig{Key: sign(lic)})
				Expect(warning()).To(BeEmpty())
				keys = announcements(svc)
				StartRun(svc.Run)
			}
			It("Should warn and announce it once the warning time starts", func(
				ctx SpecContext,
			) {
				run(ctx, newLicense())
				pass(exp.Add(-8 * day))
				Expect(warning()).To(BeEmpty())
				Expect(keys).ToNot(Receive())
				pass(exp.Add(-6 * day))
				Expect(warning()).To(Equal(
					"license expires on " + exp.Local().Format(time.DateOnly),
				))
				Expect(keys).To(Receive(Equal(license.ResourceKey)))
				pass(exp.Add(-5 * day))
				Expect(keys).ToNot(Receive())
			})
			It("Should name the grace period after the expiry", func(ctx SpecContext) {
				run(ctx, newLicense())
				pass(exp.Add(day))
				Expect(warning()).To(ContainSubstring("grace period ends on"))
				Expect(svc.Check()).To(Succeed())
			})
			It("Should keep the license and its warning past the grace period", func(
				ctx SpecContext,
			) {
				run(ctx, newLicense())
				pass(exp.Add(day))
				before := svc.Retrieve()
				pass(exp.Add(15 * day))
				Expect(svc.Retrieve()).To(Equal(before))
				Expect(svc.Check()).To(Succeed())
			})
			It("Should stay missing and announce nothing without a license", func(
				ctx SpecContext,
			) {
				svc = open(ctx, clocked)
				keys = announcements(svc)
				StartRun(svc.Run)
				pass(exp.Add(day))
				Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
				Expect(warning()).To(BeEmpty())
				Expect(keys).ToNot(Receive())
			})
			It("Should name the version cap past the grace period", func(
				ctx SpecContext,
			) {
				lic := newLicense()
				lic.MaxVersion = new("0.60")
				run(ctx, lic)
				pass(exp.Add(day))
				Expect(warning()).To(ContainSubstring("grace period ends on"))
				Expect(keys).To(Receive(Equal(license.ResourceKey)))
				pass(exp.Add(15 * day))
				Expect(warning()).To(
					ContainSubstring("this version is covered up to 0.60"),
				)
				Expect(keys).To(Receive(Equal(license.ResourceKey)))
				Expect(svc.Check()).To(Succeed())
			})
		})
	})

	Describe("Run", func() {
		It("Should return an error when called twice", func(ctx SpecContext) {
			svc := open(ctx)
			StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func(ctx SpecContext) {
			svc := open(ctx)
			stop := StartRun(svc.Run)
			Expect(svc.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
			stop()
			Expect(svc.Close()).To(Succeed())
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			svc := open(ctx)
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("Activate", func() {
		var svc *license.Service
		BeforeEach(func(ctx SpecContext) { svc = open(ctx) })

		It("should accept a subscription before expiry", func(ctx SpecContext) {
			info := MustSucceed(svc.Activate(ctx, sign(newLicense())))
			Expect(info.State).To(Equal(license.StateOk))
			Expect(info.Warning).To(BeEmpty())
		})
		It("should refuse a numeric key", func(ctx SpecContext) {
			Expect(svc.Activate(ctx, numericKey)).Error().To(SatisfyAll(
				MatchError(license.ErrInvalid),
				MatchError(
					ContainSubstring("numeric license keys are no longer accepted"),
				),
			))
		})
		It(
			"should keep a newer license over an older activation",
			func(ctx SpecContext) {
				older, newer := newLicense(), newLicense()
				older.Channels, newer.Channels = 100, 500
				newer.Iat = uint32(now.Unix())
				MustSucceed(svc.Activate(ctx, sign(newer)))
				info := MustSucceed(svc.Activate(ctx, sign(older)))
				Expect(info.License.Channels).To(BeEquivalentTo(500))
				Expect(svc.Retrieve().License.Channels).To(BeEquivalentTo(500))
			},
		)
		It(
			"should hold a load until the one in flight publishes",
			func(ctx SpecContext) {
				paused := &pausedDB{
					DB:     db,
					paused: make(chan struct{}),
					resume: make(chan struct{}),
				}
				svc := open(ctx, license.ServiceConfig{DB: paused})
				release := sync.OnceFunc(func() { close(paused.resume) })
				DeferCleanup(release)
				older, newer := newLicense(), newLicense()
				older.Channels, newer.Channels = 100, 500
				newer.Iat = uint32(now.Unix())
				paused.armed.Store(true)
				olderDone, newerDone := make(chan struct{}), make(chan struct{})
				go func() {
					defer GinkgoRecover()
					MustSucceed(svc.Activate(ctx, sign(older)))
					close(olderDone)
				}()
				Eventually(paused.paused).Should(BeClosed())
				go func() {
					defer GinkgoRecover()
					MustSucceed(svc.Activate(ctx, sign(newer)))
					close(newerDone)
				}()
				Consistently(newerDone, 100*time.Millisecond).ShouldNot(BeClosed())
				release()
				Eventually(olderDone).Should(BeClosed())
				Eventually(newerDone).Should(BeClosed())
				Expect(svc.Retrieve().License.Channels).To(BeEquivalentTo(500))
			},
		)
		It("should warn when expiry is near", func(ctx SpecContext) {
			lic := newLicense()
			lic.Exp = seconds(now.Add(2 * day))
			info := MustSucceed(svc.Activate(ctx, sign(lic)))
			Expect(info.State).To(Equal(license.StateOk))
			Expect(info.Warning).To(Equal(
				"license expires on " + now.Add(2*day).Format(time.DateOnly),
			))
		})
		It(
			"should accept a subscription inside the grace window",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Exp = seconds(now.Add(-2 * day))
				info := MustSucceed(svc.Activate(ctx, sign(lic)))
				Expect(info.State).To(Equal(license.StateOk))
				Expect(info.Warning).To(ContainSubstring("grace"))
			},
		)
		It("should refuse a subscription past the grace window", func(ctx SpecContext) {
			lic := newLicense()
			lic.Exp = seconds(now.Add(-20 * day))
			Expect(svc.Activate(ctx, sign(lic))).Error().
				To(MatchError(license.ErrExpired))
			Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
		})
		perpetual := func(ceiling string) license.License {
			lic := newLicense()
			lic.Exp = nil
			lic.MaxVersion = new(ceiling)
			return lic
		}
		DescribeTable("should accept a perpetual license up to its ceiling",
			func(ctx SpecContext, ceiling string) {
				info := MustSucceed(svc.Activate(ctx, sign(perpetual(ceiling))))
				Expect(info.State).To(Equal(license.StateOk))
				Expect(info.Warning).To(BeEmpty())
			},
			Entry("under", "0.62"),
			Entry("at", "0.60"),
		)
		DescribeTable("should refuse a perpetual license past its ceiling",
			func(ctx SpecContext, ceiling string) {
				Expect(svc.Activate(ctx, sign(perpetual(ceiling)))).Error().To(And(
					MatchError(license.ErrExpired),
					MatchError(ContainSubstring(
						"license covers versions up to %s, this Core is 0.60.1",
						ceiling,
					)),
				))
				Expect(svc.Retrieve().State).To(Equal(license.StateMissing))
			},
			Entry("over", "0.59"),
			Entry("over when compared as numbers", "0.9"),
		)
		It(
			"should refuse a license with neither expiry nor ceiling",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Exp = nil
				Expect(svc.Activate(ctx, sign(lic))).Error().
					To(MatchError(license.ErrInvalid))
			},
		)
		It("should refuse a ceiling that does not parse", func(ctx SpecContext) {
			lic := newLicense()
			lic.MaxVersion = new("latest")
			Expect(svc.Activate(ctx, sign(lic))).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should fall back to the ceiling past expiry", func(ctx SpecContext) {
			lic := newLicense()
			lic.Exp = seconds(now.Add(-100 * day))
			lic.MaxVersion = new("0.62")
			info := MustSucceed(svc.Activate(ctx, sign(lic)))
			Expect(info.State).To(Equal(license.StateOk))
			Expect(info.Warning).To(ContainSubstring("subscription ended"))
		})
		It(
			"should refuse a fallback whose ceiling is below this version",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Exp = seconds(now.Add(-100 * day))
				lic.MaxVersion = new("0.59")
				Expect(svc.Activate(ctx, sign(lic))).Error().
					To(MatchError(license.ErrExpired))
			},
		)
		It(
			"should refuse a Desktop license on a Core that is not loopback",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Edition = license.EditionDesktop
				Expect(svc.Activate(ctx, sign(lic))).Error().
					To(MatchError(license.ErrEdition))
			},
		)
		It("should accept a Desktop license on a loopback Core", func(ctx SpecContext) {
			svc = open(ctx, license.ServiceConfig{Loopback: new(true)})
			lic := newLicense()
			lic.Edition = license.EditionDesktop
			Expect(MustSucceed(svc.Activate(ctx, sign(lic))).State).
				To(Equal(license.StateOk))
		})
		It(
			"should skip a stored Desktop license once the Core is not loopback",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.Edition = license.EditionDesktop
				store(ctx, lic)
				Expect(open(ctx).Retrieve().State).To(Equal(license.StateMissing))
			},
		)
		It("should refuse a license bound to other machines", func(ctx SpecContext) {
			lic := newLicense()
			lic.Fingerprints = []string{"0000"}
			Expect(svc.Activate(ctx, sign(lic))).Error().
				To(MatchError(license.ErrFingerprint))
		})
		It("should accept a license bound to this fingerprint", func(ctx SpecContext) {
			fingerprint := svc.Retrieve().Fingerprint
			if len(fingerprint) == 0 {
				Skip("this machine has no hashable network interface")
			}
			lic := newLicense()
			lic.Fingerprints = []string{"0000", fingerprint[0]}
			MustSucceed(svc.Activate(ctx, sign(lic)))
		})
		It("should take the fingerprint of its config over that of the machine", func(
			ctx SpecContext,
		) {
			fingerprint := license.Fingerprint{"a1", "2:b2"}
			svc := open(ctx, license.ServiceConfig{Fingerprint: fingerprint})
			Expect(svc.Retrieve().Fingerprint).To(Equal(fingerprint))
			lic := newLicense()
			lic.Fingerprints = []string{"a1"}
			info := MustSucceed(svc.Activate(ctx, sign(lic)))
			Expect(info.State).To(Equal(license.StateOk))
			Expect(info.Fingerprint).To(Equal(fingerprint))
		})
		It("should hash each hardware address under both schemes", func() {
			ifaces := MustSucceed(net.Interfaces())
			addrs := make([]string, 0, len(ifaces))
			for _, iface := range ifaces {
				if iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 ||
					len(iface.HardwareAddr) == 0 {
					continue
				}
				addrs = append(addrs, iface.HardwareAddr.String())
			}
			slices.Sort(addrs)
			addrs = slices.Compact(addrs)
			salt := []byte("synnax-license-fingerprint")
			argon := make([]string, 0, len(addrs))
			derived := make([]string, 0, len(addrs))
			for _, addr := range addrs {
				argon = append(argon, hex.EncodeToString(
					argon2.IDKey([]byte(addr), salt, 1, 4*1024, 1, 32),
				))
				derived = append(derived, "2:"+hex.EncodeToString(
					MustSucceed(pbkdf2.Key(sha512.New, addr, salt, 220_000, 32)),
				))
			}
			Expect(svc.Retrieve().Fingerprint).
				To(Equal(license.Fingerprint(slices.Concat(argon, derived))))
		})
		It(
			"should accept a scheme 2 license key bound to this machine",
			func(ctx SpecContext) {
				hash, ok := lo.Find(svc.Retrieve().Fingerprint, func(t string) bool {
					return strings.HasPrefix(t, "2:")
				})
				if !ok {
					Skip("this machine has no hashable network interface")
				}
				lic := newLicense()
				lic.FingerprintScheme = 2
				lic.Fingerprints = []string{"0000", strings.TrimPrefix(hash, "2:")}
				Expect(MustSucceed(svc.Activate(ctx, sign(lic))).State).
					To(Equal(license.StateOk))
			},
		)
		It(
			"should refuse a scheme 2 license key bound to other machines",
			func(ctx SpecContext) {
				lic := newLicense()
				lic.FingerprintScheme = 2
				lic.Fingerprints = []string{"0000"}
				Expect(svc.Activate(ctx, sign(lic))).Error().
					To(MatchError(license.ErrFingerprint))
			},
		)
		It("should refuse hashes from a scheme this Core does not implement", func(
			ctx SpecContext,
		) {
			fingerprint := svc.Retrieve().Fingerprint
			if len(fingerprint) == 0 {
				Skip("this machine has no hashable network interface")
			}
			lic := newLicense()
			lic.FingerprintScheme = 3
			lic.Fingerprints = []string{fingerprint[0]}
			Expect(svc.Activate(ctx, sign(lic))).Error().
				To(MatchError(license.ErrFingerprint))
		})
		It("should reject an invalid license key", func(ctx SpecContext) {
			Expect(svc.Activate(ctx, "nope")).Error().
				To(MatchError(license.ErrInvalid))
		})
		It("should announce an activated license", func(ctx SpecContext) {
			keys := announcements(svc)
			MustSucceed(svc.Activate(ctx, sign(newLicense())))
			Expect(keys).To(Receive(Equal(license.ResourceKey)))
		})
		It("should not announce a refused license key", func(ctx SpecContext) {
			keys := announcements(svc)
			Expect(svc.Activate(ctx, "nope")).Error().
				To(MatchError(license.ErrInvalid))
			Expect(keys).ToNot(Receive())
		})
		It("should enforce the channel cap", func(ctx SpecContext) {
			lic := newLicense()
			lic.Channels = 10
			MustSucceed(svc.Activate(ctx, sign(lic)))
			Expect(svc.CheckChannelLimit(10)).To(Succeed())
			Expect(svc.CheckChannelLimit(11)).To(MatchError(license.ErrTooMany))
		})
		It("should carry the channel cap across the wire", func(ctx SpecContext) {
			lic := newLicense()
			lic.Channels = 10
			MustSucceed(svc.Activate(ctx, sign(lic)))
			codec := errors.NewCodec(license.ErrorProvider())
			pld := codec.Encode(svc.CheckChannelLimit(11), false)
			Expect(pld.Type).To(Equal("sy.license.too_many"))
			Expect(pld.Data).To(ContainSubstring("limit is 10 channels"))
			Expect(pld.Data).To(ContainSubstring(license.ErrTooMany.Error()))
			Expect(codec.Decode(pld)).To(And(
				MatchError(license.ErrTooMany),
				MatchError(ContainSubstring("limit is 10 channels")),
			))
		})
		It("should not cap a license with a zero cap", func(ctx SpecContext) {
			MustSucceed(svc.Activate(ctx, sign(newLicense())))
			Expect(svc.CheckChannelLimit(1 << 19)).To(Succeed())
		})
	})

	Describe("Deactivate", func() {
		var svc *license.Service
		BeforeEach(func(ctx SpecContext) { svc = open(ctx) })

		It("should leave the Core without a license", func(ctx SpecContext) {
			lic := newLicense()
			MustSucceed(svc.Activate(ctx, sign(lic)))
			info := MustSucceed(svc.Deactivate(ctx, lic.Jti))
			Expect(info.State).To(Equal(license.StateMissing))
			Expect(info.License).To(BeNil())
			Expect(svc.Check()).To(MatchError(license.ErrMissing))
		})
		It("should keep the license removed across a reopen", func(ctx SpecContext) {
			lic := newLicense()
			MustSucceed(svc.Activate(ctx, sign(lic)))
			MustSucceed(svc.Deactivate(ctx, lic.Jti))
			Expect(svc.Close()).To(Succeed())
			Expect(open(ctx).Retrieve().State).To(Equal(license.StateMissing))
		})
		It("should fall back to another stored license", func(ctx SpecContext) {
			older, newer := newLicense(), newLicense()
			older.Channels, newer.Channels = 100, 500
			newer.Iat = uint32(now.Unix())
			MustSucceed(svc.Activate(ctx, sign(older)))
			MustSucceed(svc.Activate(ctx, sign(newer)))
			info := MustSucceed(svc.Deactivate(ctx, newer.Jti))
			Expect(info.State).To(Equal(license.StateOk))
			Expect(info.License.Channels).To(BeEquivalentTo(100))
		})
		It(
			"should change nothing for a license that is not stored",
			func(ctx SpecContext) {
				lic := newLicense()
				MustSucceed(svc.Activate(ctx, sign(lic)))
				info := MustSucceed(svc.Deactivate(ctx, uuid.New()))
				Expect(info.State).To(Equal(license.StateOk))
				Expect(info.License.Jti).To(Equal(lic.Jti))
			},
		)
		It("should announce a removed license", func(ctx SpecContext) {
			lic := newLicense()
			MustSucceed(svc.Activate(ctx, sign(lic)))
			keys := announcements(svc)
			MustSucceed(svc.Deactivate(ctx, lic.Jti))
			Expect(keys).To(Receive(Equal(license.ResourceKey)))
		})
	})

	Describe("CheckUpdate", func() {
		// expired returns a license whose term ended and that covers versions up to
		// ceiling.
		expired := func(ceiling string) *license.License {
			lic := newLicense()
			lic.Exp = seconds(now.Add(-100 * day))
			lic.MaxVersion = new(ceiling)
			return &lic
		}
		It(
			"should refuse an update from a version that only the license covers",
			func(ctx SpecContext) {
				store(ctx, *expired("0.59"))
				Expect(open(ctx).CheckUpdate("0.59.3")).To(And(
					MatchError(license.ErrExpired),
					MatchError(ContainSubstring(
						"license covers versions up to 0.59, this Core is 0.60.1",
					)),
				))
			},
		)
		DescribeTable(
			"should allow an update that keeps the license",
			func(ctx SpecContext, lic *license.License) {
				if lic != nil {
					store(ctx, *lic)
				}
				Expect(open(ctx).CheckUpdate("0.59.3")).To(Succeed())
			},
			Entry("with a license that covers this Core", new(newLicense())),
			Entry("with a license that covered neither version", expired("0.58")),
			Entry("without a license", nil),
		)
	})
})
