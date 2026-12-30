// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Log", func() {
	Describe("ReadLog", func() {
		const older, oldest = "synnax-2026-12-02T10-00-00.000.log",
			"synnax-2026-12-01T10-00-00.000.log"
		var dir, path string
		BeforeEach(func() {
			dir = GinkgoT().TempDir()
			path = filepath.Join(dir, "synnax.log")
		})
		put := func(name, text string) {
			GinkgoHelper()
			root := MustOpen(os.OpenRoot(dir))
			Expect(root.WriteFile(name, []byte(text), 0o600)).To(Succeed())
		}
		compress := func(text string) string {
			GinkgoHelper()
			var b bytes.Buffer
			w := gzip.NewWriter(&b)
			MustSucceed(w.Write([]byte(text)))
			Expect(w.Close()).To(Succeed())
			return b.String()
		}
		read := func(limit int) string {
			GinkgoHelper()
			return string(MustSucceed(installation.ReadLog(path, limit)))
		}

		It("Should return a log that is shorter than the limit", func() {
			put("synnax.log", "one\ntwo\n")
			Expect(read(100)).To(Equal("one\ntwo\n"))
		})

		It("Should return no log for a Core that keeps none", func() {
			Expect(installation.ReadLog("", 100)).To(BeEmpty())
		})

		It("Should return a log that is as long as the limit", func() {
			put("synnax.log", "one\ntwo\n")
			Expect(read(8)).To(Equal("one\ntwo\n"))
		})

		It("Should leave out a line that does not fit", func() {
			put("synnax.log", "one\ntwo\n")
			Expect(read(7)).To(Equal("two\n"))
			Expect(read(4)).To(Equal("two\n"))
		})

		It("Should return nothing when the last line does not fit", func() {
			put("synnax.log", "one\ntwo\n")
			Expect(read(3)).To(BeEmpty())
		})

		It("Should return nothing when there is no log", func() {
			Expect(read(100)).To(BeEmpty())
			path = filepath.Join(dir, "none", "synnax.log")
			Expect(read(100)).To(BeEmpty())
		})

		It("Should put the older files before the log", func() {
			put("synnax.log", "five\n")
			put(older, "three\nfour\n")
			put(oldest+".gz", compress("one\ntwo\n"))
			Expect(read(100)).To(Equal("one\ntwo\nthree\nfour\nfive\n"))
		})

		It("Should stop at the first line that does not fit", func() {
			put("synnax.log", "five\n")
			put(older, "three\nfour\n")
			put(oldest, "1\n")
			Expect(read(13)).To(Equal("four\nfive\n"))
		})

		It("Should return the end of a compressed file", func() {
			put("synnax.log", "five\n")
			put(older+".gz", compress(strings.Repeat("a long line\n", 1000)+"four\n"))
			Expect(read(12)).To(Equal("four\nfive\n"))
		})

		It("Should read a file that the Core compresses only one time", func() {
			put("synnax.log", "five\n")
			put(older, "three\nfour\n")
			put(older+".gz", compress("three\nfour\n")[:10])
			Expect(read(100)).To(Equal("three\nfour\nfive\n"))
		})

		It("Should return the newer lines when an older file is damaged", func() {
			put("synnax.log", "five\n")
			put(older+".gz", "not a compressed file")
			Expect(read(100)).To(Equal("five\n"))
		})

		DescribeTable("Should leave out a file that is not an older log",
			func(name string) {
				put("synnax.log", "five\n")
				put(name, "not the log\n")
				Expect(read(100)).To(Equal("five\n"))
			},
			Entry("another log", "driver-2026-12-02T10-00-00.000.log"),
			Entry("the crash log", "crash.log"),
			Entry("a copy that a person made", "synnax-copy.log"),
			Entry("another kind of file", "synnax-2026-12-02T10-00-00.000.txt"),
		)
	})

	Describe("LastLines", func() {
		DescribeTable("Should return whole lines",
			func(limit int, want string) {
				got := installation.LastLines([]byte("one\ntwo\n"), limit)
				Expect(string(got)).To(Equal(want))
			},
			Entry("all", 8, "one\ntwo\n"),
			Entry("the last one", 7, "two\n"),
			Entry("none", 3, ""),
		)
	})

	Describe("PlainText", func() {
		It("Should remove the colors and keep the lines", func() {
			Expect(installation.PlainText("\x1b[1;31mFATAL\x1b[0m no [disk]\n")).
				To(Equal("FATAL no [disk]\n"))
		})
	})

	DescribeTable("Printable should return a line that controls no terminal",
		func(text, printed string) {
			Expect(installation.Printable(text)).To(Equal(printed))
		},
		Entry("with no control character", "Prüfstand 1 → ok", "Prüfstand 1 → ok"),
		Entry("with a color", "\x1b[31mred\x1b[0m", "red"),
		Entry("with another escape", "\x1b[2J cleared", " [2J cleared"),
		Entry("with a line end", "a\r\nb", "a  b"),
		Entry("with a delete and a C1 code", "a\x7fb\u009bc", "a b c"),
	)

	Describe("ParseLog", func() {
		It("Should return each part of an entry", func() {
			entries := installation.ParseLog(
				[]byte(`{"level":"error","ts":1766500000.5,` +
					`"logger":"sy.driver","caller":"driver/driver.go:10","msg":"failed to ` +
					`start","path":"/data","count":3,"ok":true,"error":"no \"disk\"",` +
					`"errorVerbose":"no disk\nmain.go","stacktrace":"main.go"}` + "\n"),
			)
			Expect(entries).To(Equal([]installation.LogEntry{{
				Time:    telem.NewTimeStamp(time.Unix(1766500000, 5e8)),
				Level:   installation.LogLevelError,
				Logger:  "sy.driver",
				Message: "failed to start",
				Error:   new(`no "disk"`),
				Fields:  new("path=/data count=3 ok=true"),
			}}))
		})

		DescribeTable("Should return an entry of the Driver as the Core logs it",
			func(caller string, callers int) {
				var log bytes.Buffer
				logger := zap.New(
					alamos.CustomZapCore(
						zapcore.NewCore(
							zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
							zapcore.AddSync(&log),
							zap.InfoLevel,
						),
						errors.NewCodec(),
					),
					zap.AddCaller(),
				)
				logger.Info("cannot load a library", zap.String("caller", caller))
				Expect(strings.Count(log.String(), `"caller":`)).To(Equal(callers))
				Expect(installation.ParseLog(log.Bytes())).To(HaveExactElements(And(
					HaveField("Message", "cannot load a library"),
					HaveField("Fields", BeNil()),
				)))
			},
			Entry("with the place in its code", "rack.cpp:33", 1),
			Entry("with no place", "", 2),
		)

		It("Should return entries in the order of the log", func() {
			entries := installation.ParseLog([]byte(
				`{"level":"info","ts":1,"msg":"one"}` + "\n" +
					`{"level":"info","ts":2,"msg":"two"}`,
			))
			Expect(entries).To(HaveLen(2))
			Expect(entries[0].Message).To(Equal("one"))
			Expect(entries[1].Message).To(Equal("two"))
			Expect(entries[1].Error).To(BeNil())
			Expect(entries[1].Fields).To(BeNil())
		})

		It("Should return text that cannot control a terminal", func() {
			entries := installation.ParseLog([]byte(`{"level":"info","ts":1,` +
				`"msg":"\u001b[33mstops\u001b[0m\nnow","error":"a\tb\u001b]0;c",` +
				`"path":"d\re"}`))
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Message).To(Equal("stops now"))
			Expect(entries[0].Error).To(HaveValue(Equal("a b ]0;c")))
			Expect(entries[0].Fields).To(HaveValue(Equal("path=d e")))
		})

		DescribeTable("Should return a level that the client knows",
			func(name string, level installation.LogLevel) {
				entries := installation.ParseLog(
					[]byte(`{"level":"` + name + `","ts":1,"msg":"one"}`),
				)
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].Level).To(Equal(level))
			},
			Entry("debug", "debug", installation.LogLevelDebug),
			Entry("info", "info", installation.LogLevelInfo),
			Entry("warn", "warn", installation.LogLevelWarn),
			Entry("error", "error", installation.LogLevelError),
			Entry("dpanic", "dpanic", installation.LogLevelFatal),
			Entry("panic", "panic", installation.LogLevelFatal),
			Entry("fatal", "fatal", installation.LogLevelFatal),
		)

		DescribeTable(
			"Should leave out a line that the Core did not write",
			func(line string) {
				Expect(installation.ParseLog([]byte(line + "\n"))).To(BeEmpty())
			},
			Entry("an empty line", ""),
			Entry("text", "panic: out of memory"),
			Entry("a number", "12"),
			Entry("a list", `["level","info"]`),
			Entry("half an entry", `{"level":"info","ts":1,"msg":"on`),
			Entry("an entry with no time", `{"level":"info","msg":"one"}`),
			Entry(
				"an entry whose time is text",
				`{"level":"info","ts":"1","msg":"one"}`,
			),
			Entry("an entry with no level", `{"ts":1,"msg":"one"}`),
			Entry(
				"an entry of an unknown level",
				`{"level":"loud","ts":1,"msg":"one"}`,
			),
		)
	})
})
