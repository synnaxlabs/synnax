// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/driver"
	"github.com/synnaxlabs/synnax/pkg/release"
	releasetest "github.com/synnaxlabs/synnax/pkg/release/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Driver", func() {
	const (
		linux = "synnax-driver-v0.64.0-linux"
		macOS = "synnax-driver-v0.64.0-macos"
	)
	var (
		data, downloads string
		signer          releasetest.Signer
		cfg             release.Config
	)
	BeforeEach(func() {
		data, downloads = GinkgoT().TempDir(), GinkgoT().TempDir()
		signer = releasetest.NewSigner()
		cfg = release.DefaultConfig
		cfg.Ed25519Keys = map[string]string{"1": signer.Ed25519Key}
		cfg.MLDSAKeys = map[string]string{"1": signer.MLDSAKey}
	})

	// save writes the release file name and its signatures to the downloads, and
	// returns its path.
	save := func(name string) string {
		GinkgoHelper()
		path := filepath.Join(downloads, name)
		content := []byte("binary of " + name)
		for ext, b := range map[string][]byte{
			"":                 content,
			release.Ed25519Ext: signer.SignEd25519("1", name, "0.64.0", content),
			release.MLDSAExt:   signer.SignMLDSA("1", name, "0.64.0", content),
		} {
			Expect(os.WriteFile(path+ext, b, 0o600)).To(Succeed())
		}
		return path
	}

	add := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := driver.NewCmd(cfg)
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"add", "--data", data}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	added := func(name string) string {
		return filepath.Join(data, "drivers", "0.64.0", name, name)
	}

	It("Should add each file with its signatures to the data directory", func() {
		Expect(MustSucceed(add(save(linux), save(macOS)))).To(Equal(
			"Added the Driver 0.64.0 for linux.\nAdded the Driver 0.64.0 for macos.\n",
		))
		for _, name := range []string{linux, macOS} {
			for _, ext := range []string{"", release.Ed25519Ext, release.MLDSAExt} {
				want := filepath.Clean(filepath.Join(downloads, name+ext))
				Expect(os.ReadFile(filepath.Clean(added(name) + ext))).
					To(Equal(MustSucceed(os.ReadFile(want))))
			}
		}
	})

	It("Should add the other files when one of them fails", func() {
		bad := save(linux)
		Expect(os.WriteFile(bad, []byte("changed"), 0o600)).To(Succeed())
		out, err := add(bad, save(macOS))
		Expect(err).To(SatisfyAll(
			MatchError(release.ErrSignature),
			MatchError(ContainSubstring(bad)),
		))
		Expect(out).To(Equal("Added the Driver 0.64.0 for macos.\n"))
		Expect(added(linux)).ToNot(BeAnExistingFile())
		Expect(added(macOS)).To(BeAnExistingFile())
	})

	DescribeTable("Should name the signature file that is missing", func(ext string) {
		path := save(linux)
		Expect(os.Remove(path + ext)).To(Succeed())
		Expect(add(path)).Error().To(SatisfyAll(
			MatchError(release.ErrSignature),
			MatchError(ContainSubstring(path+ext+" is missing")),
		))
	},
		Entry("Ed25519", release.Ed25519Ext),
		Entry("ML-DSA", release.MLDSAExt),
	)

	DescribeTable(
		"Should refuse a file that is not a Driver release",
		func(name string) {
			Expect(add(save(name))).Error().To(SatisfyAll(
				MatchError(release.ErrName),
				MatchError(ContainSubstring("is not a Driver release file")),
			))
		},
		Entry("another name", "driver"),
		Entry("a Core", "synnax-v0.64.0-linux"),
	)

	It("Should return the error of a file that does not exist", func() {
		Expect(add(filepath.Join(downloads, linux))).Error().
			To(MatchError(os.ErrNotExist))
	})

	It("Should refuse a data directory that does not exist", func() {
		path := save(linux)
		data = filepath.Join(data, "missing")
		Expect(add(path)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("--data")),
		))
		Expect(data).ToNot(BeADirectory())
	})
})
