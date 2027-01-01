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
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/restore"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Restore", func() {
	var (
		dir, backup, keyFile string
		key                  secret.EncryptionKey
	)
	openDir := func(ctx context.Context, dir string) *storage.Layer {
		GinkgoHelper()
		return MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.0.0",
			LogFileSize: LogFileSize,
		}))
	}
	BeforeEach(func(ctx SpecContext) {
		tmp := GinkgoT().TempDir()
		dir = filepath.Join(tmp, "data")
		backup = filepath.Join(tmp, "backup.tar")
		keyFile = filepath.Join(tmp, "old.key")
		key = secret.NewEncryptionKey()
		Expect(secret.WriteEncryptionKey(keyFile, key)).To(Succeed())
		l := openDir(ctx, filepath.Join(tmp, "old"))
		Expect(secret.CheckEncryptionKey(ctx, gorp.Wrap(l.KV), key)).To(Succeed())
		Expect(l.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
		f := MustSucceed(os.Create(filepath.Clean(backup)))
		Expect(l.WriteBackup(ctx, f)).To(Succeed())
		Expect(f.Close()).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
	})

	run := func(in io.Reader, args ...string) (string, error) {
		var out bytes.Buffer
		cmd := restore.NewCmd()
		cmd.SetIn(in)
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append(args, "--data", dir))
		if err := cmd.Execute(); err != nil {
			return "", err
		}
		return out.String(), nil
	}
	entries := func() []string {
		GinkgoHelper()
		found, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			return nil
		}
		Expect(err).ToNot(HaveOccurred())
		var names []string
		for _, e := range found {
			if e.Name() != "LOCK" {
				names = append(names, e.Name())
			}
		}
		return names
	}

	DescribeTable("a restore",
		func(ctx SpecContext, answer string, args ...string) {
			out := MustSucceed(run(
				strings.NewReader(answer),
				append(args, backup, "--secrets-key-file", keyFile)...,
			))
			placed := filepath.Join(dir, "secrets.key")
			Expect(out).To(SatisfyAll(
				ContainSubstring("the samples of the channels"),
				ContainSubstring("A Driver that never stopped"),
				ContainSubstring("Two Cores with one\nidentity damage"),
				ContainSubstring("Restored the backup."),
				ContainSubstring(placed),
				ContainSubstring("The file "+keyFile+" is still there."),
			))
			Expect(secret.ReadEncryptionKey(placed)).To(Equal(key))
			Expect(secret.ReadEncryptionKey(keyFile)).To(Equal(key))
			if runtime.GOOS != "windows" {
				Expect(MustSucceed(os.Stat(placed)).Mode().Perm()).
					To(Equal(os.FileMode(0o600)))
			}
			l := openDir(ctx, dir)
			v, closer := MustSucceed2(l.KV.Get([]byte("key")))
			Expect(string(v)).To(Equal("value"))
			Expect(closer.Close()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("with an answer", "y\n"),
		Entry("with --yes", "", "--yes"),
	)

	It("Should ask about the old Core, and change nothing after a no", func() {
		out := MustSucceed(run(
			strings.NewReader("n\n"),
			backup,
			"--secrets-key-file",
			keyFile,
		))
		Expect(out).To(SatisfyAll(
			ContainSubstring("Is the old Core off, and will it stay off? [y/N]"),
			HaveSuffix("Changed nothing.\n"),
		))
		Expect(entries()).To(BeEmpty())
	})

	// place makes the data folder with a secrets.key file that holds k.
	place := func(k secret.EncryptionKey) string {
		GinkgoHelper()
		Expect(os.Mkdir(dir, 0o700)).To(Succeed())
		placed := filepath.Join(dir, "secrets.key")
		Expect(secret.WriteEncryptionKey(placed, k)).To(Succeed())
		return placed
	}
	// isResetAllowed reports whether the next start on dir may clear the secrets.
	isResetAllowed := func(ctx context.Context) bool {
		GinkgoHelper()
		l := openDir(ctx, dir)
		allowed := MustSucceed(secret.ResetAllowed(l.KV))
		Expect(MustSucceed(secret.ResetPending(l.KV))).To(BeFalse())
		Expect(l.Close(ctx)).To(Succeed())
		return allowed
	}
	// beThePrice matches the text that says what a restore without the key costs.
	beThePrice := SatisfyAll(
		ContainSubstring(
			"Unless the settings of this Core give the secrets key of the "+
				"old Core, its first start\nclears:\n",
		),
		ContainSubstring("the value of every stored secret, such as the password of a "+
			"device or the API key\n    of a link\n"),
		ContainSubstring("the password of every user\n"),
	)

	It("Should say what a restore with no key file costs, and allow it", func(
		ctx SpecContext,
	) {
		out := MustSucceed(run(strings.NewReader("y\n"), backup))
		price, _, asked := strings.Cut(out, "Is the old Core off")
		Expect(asked).To(BeTrue())
		Expect(price).To(SatisfyAll(beThePrice, Not(ContainSubstring("The file "))))
		Expect(out).To(SatisfyAll(
			ContainSubstring("Restored the backup."),
			ContainSubstring(
				"Unless the settings of this Core give the secrets key of "+
					"the old Core, its first start clears the secrets and the passwords.",
			),
			ContainSubstring("from --password, or writes a new one to "+
				filepath.Join(dir, "root-password")),
			Not(ContainSubstring("The secrets key is in")),
		))
		Expect(filepath.Join(dir, "secrets.key")).ToNot(BeAnExistingFile())
		Expect(isResetAllowed(ctx)).To(BeTrue())
	})

	It("Should use the right key in the data folder with no flag, and say so", func(
		ctx SpecContext,
	) {
		placed := place(key)
		out := MustSucceed(run(strings.NewReader("y\n"), backup))
		found, _, asked := strings.Cut(out, "Is the old Core off")
		Expect(asked).To(BeTrue())
		Expect(found).To(SatisfyAll(
			ContainSubstring("The file "+placed+" opens the secrets of this backup."),
			Not(beThePrice),
		))
		Expect(out).To(ContainSubstring("The secrets key is in " + placed))
		Expect(secret.ReadEncryptionKey(placed)).To(Equal(key))
		Expect(isResetAllowed(ctx)).To(BeFalse())
	})

	It("Should say that the key in the data folder is another one, and allow it", func(
		ctx SpecContext,
	) {
		other := secret.NewEncryptionKey()
		placed := place(other)
		out := MustSucceed(run(strings.NewReader("y\n"), backup))
		price, _, asked := strings.Cut(out, "Is the old Core off")
		Expect(asked).To(BeTrue())
		Expect(price).To(SatisfyAll(
			ContainSubstring(
				"The file "+placed+" does not open the secrets of this backup.",
			),
			beThePrice,
		))
		Expect(secret.ReadEncryptionKey(placed)).To(Equal(other))
		Expect(isResetAllowed(ctx)).To(BeTrue())
	})

	It("Should refuse a file in the data folder that holds no key", func() {
		Expect(os.Mkdir(dir, 0o700)).To(Succeed())
		placed := filepath.Join(dir, "secrets.key")
		Expect(os.WriteFile(placed, []byte("no key"), 0o600)).To(Succeed())
		Expect(run(nil, backup, "--yes")).Error().
			To(MatchError(ContainSubstring("invalid secrets key in " + placed)))
		Expect(entries()).To(Equal([]string{"secrets.key"}))
	})

	It("Should change nothing after a no with no key file", func() {
		out := MustSucceed(run(strings.NewReader("n\n"), backup))
		Expect(out).To(SatisfyAll(beThePrice, HaveSuffix("Changed nothing.\n")))
		Expect(entries()).To(BeEmpty())
	})

	It("Should take the key file that is already in the data folder", func() {
		placed := place(key)
		MustSucceed(run(nil, backup, "--secrets-key-file", placed, "--yes"))
		Expect(secret.ReadEncryptionKey(placed)).To(Equal(key))
	})

	DescribeTable("a refusal",
		func(args func() []string, expected string) {
			Expect(run(strings.NewReader(""), args()...)).Error().
				To(MatchError(ContainSubstring(expected)))
			Expect(entries()).To(BeEmpty())
		},
		Entry(
			"with a key file that does not exist",
			func() []string {
				return []string{backup, "--yes", "--secrets-key-file", keyFile + ".no"}
			},
			"old.key.no",
		),
		Entry(
			"with a file that holds no key",
			func() []string {
				return []string{backup, "--yes", "--secrets-key-file", backup}
			},
			"invalid secrets key in ",
		),
		Entry(
			"with the key of another Core",
			func() []string {
				other := keyFile + ".other"
				Expect(secret.WriteEncryptionKey(other, secret.NewEncryptionKey())).
					To(Succeed())
				return []string{backup, "--yes", "--secrets-key-file", other}
			},
			"old.key.other does not open the secrets of this backup",
		),
		Entry(
			"with a file that is not a backup",
			func() []string {
				return []string{keyFile, "--yes", "--secrets-key-file", keyFile}
			},
			"old.key is not a complete backup of a Core. A backup that an update made "+
				"goes back with `synnax update undo`",
		),
		Entry(
			"with no answer",
			func() []string { return []string{backup, "--secrets-key-file", keyFile} },
			"the input ended with no answer",
		),
	)

	It("Should refuse a folder that holds data", func() {
		MustSucceed(run(nil, backup, "--secrets-key-file", keyFile, "--yes"))
		Expect(run(nil, backup, "--secrets-key-file", keyFile, "--yes")).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("The folder of a Core that was just installed"),
			),
		))
	})
})
