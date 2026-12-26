// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/start"
)

var _ = Describe("ReadConfigFile", func() {
	const secret = "hunter2"
	var (
		v    *viper.Viper
		path string
	)
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "config.yaml")
		v = viper.New()
		v.SetConfigFile(path)
	})
	put := func(text string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(text), 0o600)).To(Succeed())
	}

	It("Should read the file", func() {
		put("listen: localhost:9091\n")
		Expect(start.ReadConfigFile(v)).To(Succeed())
		Expect(v.GetString("listen")).To(Equal("localhost:9091"))
	})

	It("Should read a file that starts with a byte order mark", func() {
		put("\ufefflisten: localhost:9091\n")
		Expect(start.ReadConfigFile(v)).To(Succeed())
		Expect(v.GetString("listen")).To(Equal("localhost:9091"))
	})

	It("Should return the error of a file that does not exist", func() {
		Expect(start.ReadConfigFile(v)).To(MatchError(fs.ErrNotExist))
	})

	It("Should say where the file is wrong", func() {
		put("listen: localhost:9091\nfips: a: b\n")
		Expect(start.ReadConfigFile(v)).To(MatchError(And(
			ContainSubstring("line 2"),
			ContainSubstring("mapping values are not allowed"),
		)))
	})

	DescribeTable("Should not quote the file",
		func(text string) {
			put(text)
			Expect(start.ReadConfigFile(v)).To(MatchError(And(
				ContainSubstring("<removed>"),
				Not(ContainSubstring(secret)),
			)))
		},
		Entry("a password that starts with an asterisk", "password: *"+secret+"\n"),
		Entry("a file that is one text", secret),
		Entry("a file with no space after the key", secret+":a"),
		Entry("a key that is there twice", "a:\n  "+secret+": 1\n  "+secret+": 2\n"),
	)
})
