// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package logtext_test

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/logtext"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Read", func() {
	var path string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "synnax.log")
	})
	read := func(log string) string {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(log), 0o600)).To(Succeed())
		return string(MustSucceed(logtext.Read(path)))
	}
	// stamp returns the time that a line starts with, on a computer in any time zone.
	stamp := func(seconds, milliseconds int64) string {
		return time.Unix(seconds, milliseconds*int64(time.Millisecond)).
			Format("2006-01-02T15:04:05.000Z07:00")
	}

	It("Should return one line for each entry, oldest first", func() {
		Expect(read(
			`{"level":"info","ts":1766500000.5,"logger":"sy","msg":"it starts"}` + "\n" +
				`{"level":"warn","ts":1766500001,"msg":"it\nwaits"}` + "\n",
		)).To(Equal(
			stamp(1766500000, 500) + " INFO sy it starts\n" +
				stamp(1766500001, 0) + " WARN it waits\n",
		))
	})

	It("Should return the error and the fields of an entry", func() {
		Expect(read(
			`{"level":"error","ts":1766500000,"logger":"sy.storage",` +
				`"caller":"storage/layer.go:10","msg":"failed to write",` +
				`"path":"/data","error":"no space","count":3}` + "\n",
		)).To(Equal(
			stamp(1766500000, 0) + " ERROR sy.storage failed to write " +
				"error=no space path=/data count=3\n",
		))
	})

	It("Should fail when the Core writes no log file", func() {
		Expect(logtext.Read("")).Error().
			To(MatchError("the config file of the Core names no log file"))
	})

	DescribeTable("Should fail when the log holds no entry",
		func(log []byte) {
			if log != nil {
				Expect(os.WriteFile(path, log, 0o600)).To(Succeed())
			}
			Expect(logtext.Read(path)).Error().
				To(MatchError("the log of the Core is empty"))
		},
		Entry("no file", nil),
		Entry("an empty file", []byte{}),
		Entry("a file with no entry of the Core", []byte("text\n")),
	)
})
