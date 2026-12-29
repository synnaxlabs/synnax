// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Encryption key", func() {
	Describe("NewEncryptionKey", func() {
		It("Should return a different random key on each call", func() {
			a := secret.NewEncryptionKey()
			Expect(a).ToNot(Equal(secret.EncryptionKey{}))
			Expect(secret.NewEncryptionKey()).ToNot(Equal(a))
		})
	})

	Describe("ParseEncryptionKey", func() {
		It("Should decode a base64 key and ignore surrounding space", func() {
			k := secret.NewEncryptionKey()
			encoded := base64.StdEncoding.EncodeToString(k[:])
			Expect(secret.ParseEncryptionKey(" " + encoded + "\n")).To(Equal(k))
		})
		DescribeTable("Should reject an invalid key",
			func(s, msg string) {
				Expect(secret.ParseEncryptionKey(s)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("not base64", "not base64!", "secrets key is not base64"),
			Entry(
				"too short",
				base64.StdEncoding.EncodeToString(make([]byte, 16)),
				"secrets key is 16 bytes, not 32",
			),
			Entry("empty", "", "secrets key is 0 bytes, not 32"),
			Entry(
				"all zeros",
				base64.StdEncoding.EncodeToString(make([]byte, 32)),
				"secrets key is all zeros",
			),
		)
	})

	Describe("ReadEncryptionKey", func() {
		It("Should return the key that WriteEncryptionKey wrote", func() {
			path := filepath.Join(GinkgoT().TempDir(), "secrets.key")
			k := secret.NewEncryptionKey()
			Expect(secret.WriteEncryptionKey(path, k)).To(Succeed())
			Expect(secret.ReadEncryptionKey(path)).To(Equal(k))
		})
		It("Should make no file", func() {
			path := filepath.Join(GinkgoT().TempDir(), "secrets.key")
			Expect(secret.ReadEncryptionKey(path)).Error().
				To(MatchError(os.ErrNotExist))
			Expect(path).ToNot(BeAnExistingFile())
		})
		It("Should reject a file that holds no key", func() {
			path := filepath.Join(GinkgoT().TempDir(), "secrets.key")
			Expect(os.WriteFile(path, []byte("short"), xfs.UserRW)).To(Succeed())
			Expect(secret.ReadEncryptionKey(path)).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("WriteEncryptionKey", func() {
		It(
			"Should replace another key with a file that LoadEncryptionKey reads",
			func() {
				path := filepath.Join(GinkgoT().TempDir(), "secrets.key")
				MustSucceed(secret.LoadEncryptionKey(alamos.Instrumentation{}, path))
				k := secret.NewEncryptionKey()
				Expect(secret.WriteEncryptionKey(path, k)).To(Succeed())
				Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).
					To(Equal(k))
			},
		)
		It("Should leave a file that holds the key", func() {
			path := filepath.Join(GinkgoT().TempDir(), "secrets.key")
			k := secret.NewEncryptionKey()
			Expect(secret.WriteEncryptionKey(path, k)).To(Succeed())
			before := MustSucceed(os.Stat(path))
			Expect(secret.WriteEncryptionKey(path, k)).To(Succeed())
			Expect(os.SameFile(before, MustSucceed(os.Stat(path)))).To(BeTrue())
		})
		It("Should return the error when the folder does not exist", func() {
			missing := filepath.Join(GinkgoT().TempDir(), "nested", "secrets.key")
			Expect(secret.WriteEncryptionKey(missing, secret.NewEncryptionKey())).
				To(MatchError(os.ErrNotExist))
		})
	})

	Describe("LoadEncryptionKey", func() {
		var path string
		BeforeEach(func() {
			path = filepath.Join(GinkgoT().TempDir(), "secrets.key")
		})
		It("Should create a key file when none exists", func() {
			k := MustSucceed(secret.LoadEncryptionKey(alamos.Instrumentation{}, path))
			Expect(k).ToNot(Equal(secret.EncryptionKey{}))
			Expect(path).To(BeAnExistingFile())
		})
		It("Should return the saved key on later calls", func() {
			k := MustSucceed(secret.LoadEncryptionKey(alamos.Instrumentation{}, path))
			Expect(
				secret.LoadEncryptionKey(alamos.Instrumentation{}, path),
			).To(Equal(k))
		})
		It("Should return the key of the caller that creates the file first", func() {
			var (
				wg   sync.WaitGroup
				keys = make([]secret.EncryptionKey, 16)
				errs = make([]error, len(keys))
			)
			for i := range keys {
				wg.Go(
					func() { keys[i], errs[i] = secret.LoadEncryptionKey(alamos.Instrumentation{}, path) },
				)
			}
			wg.Wait()
			Expect(errors.Join(errs...)).To(Succeed())
			saved := MustSucceed(
				secret.LoadEncryptionKey(alamos.Instrumentation{}, path),
			)
			Expect(keys).To(HaveEach(Equal(saved)))
			Expect(os.ReadDir(filepath.Dir(path))).To(HaveLen(1))
		})
		It("Should read a file with a byte order mark", func() {
			key := secret.NewEncryptionKey()
			text := "\ufeff" + base64.StdEncoding.EncodeToString(key[:])
			Expect(os.WriteFile(path, []byte(text), xfs.UserRW)).To(Succeed())
			Expect(
				secret.LoadEncryptionKey(alamos.Instrumentation{}, path),
			).To(Equal(key))
		})
		It("Should reject a file that holds an invalid key", func() {
			Expect(os.WriteFile(path, []byte("short"), xfs.UserRW)).To(Succeed())
			Expect(
				secret.LoadEncryptionKey(alamos.Instrumentation{}, path),
			).Error().
				To(MatchError(
					ContainSubstring("invalid secrets key in " + path),
				))
		})
		It("Should return the error when the folder does not exist", func() {
			missing := filepath.Join(path, "nested", "secrets.key")
			Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, missing)).Error().
				To(MatchError(os.ErrNotExist))
		})
	})
})

var _ = Describe("OpenCipher", func() {
	var (
		db *gorp.DB
		k  secret.EncryptionKey
	)
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		k = secret.NewEncryptionKey()
	})
	It("Should open what an earlier call with the same name sealed", func(
		ctx SpecContext,
	) {
		first := MustSucceed(secret.OpenCipher(ctx, db, k, "sy_a_data_key"))
		sealed := first.Seal(nil, nil, []byte("hunter2"), []byte("data"))
		second := MustSucceed(secret.OpenCipher(ctx, db, k, "sy_a_data_key"))
		Expect(second.Open(nil, nil, sealed, []byte("data"))).
			To(Equal([]byte("hunter2")))
	})
	It("Should give each name a data key of its own", func(ctx SpecContext) {
		a := MustSucceed(secret.OpenCipher(ctx, db, k, "sy_a_data_key"))
		b := MustSucceed(secret.OpenCipher(ctx, db, k, "sy_b_data_key"))
		sealed := a.Seal(nil, nil, []byte("hunter2"), []byte("data"))
		Expect(b.Open(nil, nil, sealed, []byte("data"))).Error().
			To(MatchError(ContainSubstring("message authentication failed")))
	})
	It("Should reject a secrets key that did not encrypt the data key", func(
		ctx SpecContext,
	) {
		MustSucceed(secret.OpenCipher(ctx, db, k, "sy_a_data_key"))
		Expect(secret.OpenCipher(ctx, db, secret.NewEncryptionKey(), "sy_a_data_key")).
			Error().
			To(MatchError(ContainSubstring(
				"the secrets key does not match the key that encrypted",
			)))
	})
})

var _ = Describe("CheckEncryptionKey", func() {
	var (
		db *gorp.DB
		k  secret.EncryptionKey
	)
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		k = secret.NewEncryptionKey()
	})
	It("Should accept any key on a DB with no secrets", func(ctx SpecContext) {
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
	It("Should reject a key that did not encrypt the stored secrets", func(
		ctx SpecContext,
	) {
		secrettestutil.OpenService(ctx, db, secret.ServiceConfig{EncryptionKey: k})
		Expect(secret.CheckEncryptionKey(ctx, db, secret.NewEncryptionKey())).
			To(MatchError(ContainSubstring(
				"the secrets key does not match the key that encrypted",
			)))
		Expect(secret.CheckEncryptionKey(ctx, db, k)).To(Succeed())
	})
})
