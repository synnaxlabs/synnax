// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"os"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/driver/internal/log"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type errClosedReader struct{}

func (errClosedReader) Read([]byte) (int, error) { return 0, os.ErrClosed }
func (errClosedReader) Close() error             { return nil }

func parseLogEntries(buffer *bytes.Buffer) []map[string]any {
	GinkgoHelper()
	var entries []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buffer.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		Expect(json.Unmarshal([]byte(line), &entry)).To(Succeed())
		entries = append(entries, entry)
	}
	return entries
}

// pipeAndCollect writes input to a PipeToLogger goroutine, closes the pipe,
// waits for processing to finish, then returns the parsed JSON log entries.
func pipeAndCollect(
	logger *alamos.Logger,
	started chan<- struct{},
	startedOnce *sync.Once,
	input string,
) []map[string]any {
	GinkgoHelper()
	r, w := io.Pipe()
	buffer := &bytes.Buffer{}
	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(zap.NewDevelopmentEncoderConfig()),
		zapcore.AddSync(buffer),
		zapcore.DebugLevel,
	)
	logger = MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		log.PipeToLogger(r, logger, started, startedOnce, nil)
	}()
	MustSucceed(w.Write([]byte(input)))
	Expect(w.Close()).To(Succeed())
	Eventually(done).Should(BeClosed())
	return parseLogEntries(buffer)
}

var _ = Describe("PipeToLogger", func() {
	var (
		logger *alamos.Logger
		buffer *bytes.Buffer
	)

	BeforeEach(func() {
		buffer = &bytes.Buffer{}
		core := zapcore.NewCore(
			zapcore.NewJSONEncoder(zap.NewDevelopmentEncoderConfig()),
			zapcore.Lock(zapcore.AddSync(buffer)),
			zapcore.DebugLevel,
		)
		logger = MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
	})

	Describe("glog format", func() {
		It("Should parse an info line into level, message, and caller", func() {
			entries := pipeAndCollect(
				logger,
				nil,
				nil,
				"I20260208 14:34:21.789995 0x1fa2cec40 start.cpp:19] starting Synnax Driver v0.50.6\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "starting Synnax Driver v0.50.6"),
				HaveKeyWithValue("caller", "start.cpp:19"),
				HaveKey("T"),
				Not(HaveKey("N")),
			))
		})

		It("Should parse a warning line", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"W20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:50] something is off\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "WARN"),
				HaveKeyWithValue("M", "something is off"),
				HaveKeyWithValue("caller", "rack.cpp:50"),
			))
		})

		It("Should parse an error line", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"E20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:51] something broke\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "ERROR"),
				HaveKeyWithValue("M", "something broke"),
				HaveKeyWithValue("caller", "rack.cpp:51"),
			))
		})

		It("Should parse a fatal line as error level", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"F20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:99] fatal crash\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "ERROR"),
				HaveKeyWithValue("M", "fatal crash"),
				HaveKeyWithValue("caller", "rack.cpp:99"),
			))
		})

		It("Should parse a debug line", func() {
			entries := pipeAndCollect(
				logger,
				nil,
				nil,
				"D20260208 14:34:21.000000 0x1fa2cec40 opc.cpp:12] connecting to server\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "DEBUG"),
				HaveKeyWithValue("M", "connecting to server"),
				HaveKeyWithValue("caller", "opc.cpp:12"),
			))
		})

		It("Should handle continuation lines as info with previous caller", func() {
			entries := pipeAndCollect(
				logger,
				nil,
				nil,
				"I20260208 14:34:21.790466 0x16d327000 rack.cpp:33] real-time capabilities:\n"+
					"  priority scheduling: yes\n"+
					"  deadline scheduling: not supported\n",
			)
			Expect(entries).To(HaveLen(3))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "real-time capabilities:"),
				HaveKeyWithValue("caller", "rack.cpp:33"),
			))
			Expect(entries[1]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "priority scheduling: yes"),
				HaveKeyWithValue("caller", "rack.cpp:33"),
			))
			Expect(entries[2]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "deadline scheduling: not supported"),
				HaveKeyWithValue("caller", "rack.cpp:33"),
			))
		})

		It("Should detect started successfully", func() {
			started := make(chan struct{})
			once := &sync.Once{}
			entries := pipeAndCollect(
				logger,
				started,
				once,
				"I20260208 14:34:22.000000 0x16d327000 rack.cpp:200] started successfully\n",
			)
			Expect(started).To(BeClosed())
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "started successfully"),
			))
		})

		It("Should update caller across consecutive lines", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"I20260208 14:34:21.000000 0x16d327000 rack.cpp:33] first\n"+
					"I20260208 14:34:21.000001 0x16d327000 config.cpp:50] second\n",
			)
			Expect(entries).To(HaveLen(2))
			Expect(entries[0]).To(HaveKeyWithValue("caller", "rack.cpp:33"))
			Expect(entries[1]).To(HaveKeyWithValue("caller", "config.cpp:50"))
		})
	})

	Describe("bracketed format", func() {
		It("Should parse caller and named logger without leading brackets", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"I [mock] [main.go] test message\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "test message"),
				HaveKeyWithValue("N", "main.go"),
				HaveKeyWithValue("caller", "mock"),
			))
		})

		It("Should detect started successfully", func() {
			started := make(chan struct{})
			once := &sync.Once{}
			entries := pipeAndCollect(logger, started, once,
				"I [mock] [main.go] started successfully\n",
			)
			Expect(started).To(BeClosed())
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(HaveKeyWithValue("M", "started successfully"))
		})
	})

	Describe("started channel safety", func() {
		It(
			"Should not panic when started message appears on two concurrent pipes",
			func() {
				started := make(chan struct{})
				once := &sync.Once{}
				r1, w1 := io.Pipe()
				r2, w2 := io.Pipe()
				done1 := make(chan struct{})
				done2 := make(chan struct{})
				go func() {
					defer close(done1)
					log.PipeToLogger(r1, logger, started, once, nil)
				}()
				go func() {
					defer close(done2)
					log.PipeToLogger(r2, logger, started, once, nil)
				}()
				MustSucceed(w1.Write([]byte(
					"I20260208 14:34:22.000000 0x16d327000 rack.cpp:200] started successfully\n",
				)))
				MustSucceed(w2.Write([]byte(
					"I20260208 14:34:22.000000 0x16d327000 rack.cpp:200] started successfully\n",
				)))
				Expect(w1.Close()).To(Succeed())
				Expect(w2.Close()).To(Succeed())
				Eventually(done1).Should(BeClosed())
				Eventually(done2).Should(BeClosed())
				Expect(started).To(BeClosed())
			},
		)
	})

	It("Should warn on empty lines", func() {
		entries := pipeAndCollect(logger, nil, nil, "\n")
		Expect(entries).To(HaveLen(1))
		Expect(entries[0]).To(And(
			HaveKeyWithValue("L", "WARN"),
			HaveKeyWithValue("M", "received empty log line from the Driver"),
			Not(HaveKey("caller")),
		))
	})

	It("Should return cleanly when reader closes", func() {
		r, w := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			log.PipeToLogger(r, logger, nil, nil, nil)
		}()
		Expect(w.Close()).To(Succeed())
		Eventually(done).Should(BeClosed())
	})

	It("Should suppress os.ErrClosed error", func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			log.PipeToLogger(errClosedReader{}, logger, nil, nil, nil)
		}()
		Eventually(done).Should(BeClosed())
		Expect(buffer.String()).ToNot(ContainSubstring("ERROR"))
	})

	Describe("last error", func() {
		lastError := func(input string) string {
			GinkgoHelper()
			return log.PipeToLogger(
				io.NopCloser(strings.NewReader(input)),
				logger,
				nil,
				nil,
				nil,
			)
		}

		It("Should report a load on the first formatted line only", func() {
			var calls []bool
			log.PipeToLogger(
				io.NopCloser(strings.NewReader(
					"driver: loading\n"+
						"I20260208 14:34:21.000000 0x1 rack.cpp:50] first\n"+
						"I20260208 14:34:21.000000 0x1 rack.cpp:51] second\n",
				)),
				logger,
				nil,
				nil,
				func(crashed bool) { calls = append(calls, crashed) },
			)
			Expect(calls).To(Equal([]bool{false}))
		})

		It("Should report a crash banner as a crashed load", func() {
			var calls []bool
			log.PipeToLogger(
				io.NopCloser(strings.NewReader(
					"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n",
				)),
				logger,
				nil,
				nil,
				func(crashed bool) { calls = append(calls, crashed) },
			)
			Expect(calls).To(Equal([]bool{true}))
		})

		It("Should not report a load for a loader error", func() {
			var calls []bool
			log.PipeToLogger(
				io.NopCloser(strings.NewReader(
					"driver: version `GLIBC_2.39' not found\n",
				)),
				logger,
				nil,
				nil,
				func(crashed bool) { calls = append(calls, crashed) },
			)
			Expect(calls).To(BeEmpty())
		})

		It("Should return the message of the last error line", func() {
			Expect(lastError(
				"E20260208 14:34:21.000000 0x1 rack.cpp:50] first\n" +
					"E20260208 14:34:21.000000 0x1 rack.cpp:51] second\n" +
					"I20260208 14:34:21.000000 0x1 rack.cpp:52] after\n",
			)).To(Equal("second"))
		})

		It("Should return a line written before the first formatted line", func() {
			Expect(lastError(
				"driver: version `GLIBC_2.39' not found (required by driver)\n",
			)).To(Equal("driver: version `GLIBC_2.39' not found (required by driver)"))
		})

		It("Should return a loader error with brackets in its prefix", func() {
			Expect(lastError(
				"dyld[1234]: Library not loaded: @rpath/libfoo.dylib\n",
			)).To(Equal("dyld[1234]: Library not loaded: @rpath/libfoo.dylib"))
		})

		It("Should not return a continuation line of an info line", func() {
			Expect(lastError(
				"I20260208 14:34:21.000000 0x1 rack.cpp:50] running\n" +
					"  continued\n",
			)).To(BeEmpty())
		})

		It("Should return the banner of a crash dump", func() {
			Expect(lastError(
				"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n" +
					"stack trace:\n",
			)).To(Equal("*** synnax-driver crashed: SIGSEGV (segmentation fault) ***"))
		})
	})

	Describe("crash output", func() {
		It(
			"Should collapse a multi-line signal crash dump into one error entry",
			func() {
				entries := pipeAndCollect(logger, nil, nil,
					"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n"+
						"stack trace:\n"+
						"0   driver  0x000000010000a1b0  synnax::run() + 48\n",
				)
				Expect(entries).To(HaveLen(1))
				Expect(entries[0]).To(And(
					HaveKeyWithValue("L", "ERROR"),
					HaveKeyWithValue("M",
						"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n"+
							"stack trace:\n"+
							"0   driver  0x000000010000a1b0  synnax::run() + 48"),
				))
			},
		)

		It(
			"Should log an unhandled-exception dump at error level including what()",
			func() {
				entries := pipeAndCollect(logger, nil, nil,
					"*** synnax-driver terminated: unhandled exception ***\n"+
						"  what(): boom-message\n"+
						"stack trace:\n",
				)
				Expect(entries).To(HaveLen(1))
				Expect(entries[0]).To(And(
					HaveKeyWithValue("L", "ERROR"),
					HaveKeyWithValue("M", ContainSubstring("boom-message")),
				))
			},
		)

		It(
			"Should preserve bracketed frame lines instead of parsing them as glog",
			func() {
				frame := "./driver(_ZN3foo3barEv+0x18) [0x55a3c1d2e4f0]"
				entries := pipeAndCollect(logger, nil, nil,
					"*** synnax-driver crashed: SIGABRT (abort) ***\n"+
						"stack trace:\n"+frame+"\n",
				)
				Expect(entries).To(HaveLen(1))
				Expect(entries[0]).To(And(
					HaveKeyWithValue("L", "ERROR"),
					HaveKeyWithValue("M", ContainSubstring(frame)),
					Not(HaveKey("N")),
				))
			},
		)

		It("Should escalate only after the crash banner", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"I20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:50] running normally\n"+
					"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n"+
					"stack trace:\n",
			)
			Expect(entries).To(HaveLen(2))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "INFO"),
				HaveKeyWithValue("M", "running normally"),
			))
			Expect(entries[1]).To(And(
				HaveKeyWithValue("L", "ERROR"),
				HaveKeyWithValue("M", ContainSubstring(
					"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***",
				)),
			))
		})

		It("Should not warn on blank lines within a crash dump", func() {
			entries := pipeAndCollect(logger, nil, nil,
				"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n"+
					"\n"+
					"stack trace:\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(HaveKeyWithValue("L", "ERROR"))
		})
	})

	Describe("Go stacktrace suppression", func() {
		// The harness logger above has no AddStacktrace, so it cannot show suppression.
		// pipeProd mirrors the production server's logger (a Go stacktrace attached to
		// every Error entry) so the suppression on forwarded content is observable.
		// zap.NewDevelopmentEncoderConfig encodes that stacktrace under "S".
		newProd := func() (*alamos.Logger, *bytes.Buffer) {
			GinkgoHelper()
			buf := &bytes.Buffer{}
			l := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(
					zapcore.NewCore(
						zapcore.NewJSONEncoder(zap.NewDevelopmentEncoderConfig()),
						zapcore.AddSync(buf),
						zapcore.DebugLevel,
					),
					zap.AddStacktrace(zapcore.ErrorLevel),
				),
			}))
			return l, buf
		}
		pipeProd := func(input string) []map[string]any {
			GinkgoHelper()
			l, buf := newProd()
			r, w := io.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				log.PipeToLogger(r, l, nil, nil, nil)
			}()
			MustSucceed(w.Write([]byte(input)))
			Expect(w.Close()).To(Succeed())
			Eventually(done).Should(BeClosed())
			return parseLogEntries(buf)
		}

		It("Should keep the Go stacktrace on a direct error (control)", func() {
			l, buf := newProd()
			l.Error("reader failure")
			entries := parseLogEntries(buf)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(HaveKey("S"))
		})

		It(
			"Should not attach a Go stacktrace to a forwarded driver error line",
			func() {
				entries := pipeProd(
					"E20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:99] boom\n",
				)
				Expect(entries).To(HaveLen(1))
				Expect(entries[0]).To(And(
					HaveKeyWithValue("L", "ERROR"),
					Not(HaveKey("S")),
				))
			},
		)

		It("Should not attach a Go stacktrace to a crash dump", func() {
			entries := pipeProd(
				"*** synnax-driver crashed: SIGSEGV (segmentation fault) ***\n" +
					"stack trace:\n" +
					"0   driver  0x000000010000a1b0  synnax::run() + 48\n",
			)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0]).To(And(
				HaveKeyWithValue("L", "ERROR"),
				Not(HaveKey("S")),
			))
		})
	})
})

var _ = Describe("ParseLine", func() {
	Describe("glog format", func() {
		It("Should parse an info line", func() {
			p := log.ParseLine(
				"I20260208 14:34:21.789995 0x1fa2cec40 start.cpp:19] starting Synnax Driver v0.50.6",
				"",
			)
			Expect(p.Level).To(Equal(byte('I')))
			Expect(p.Caller).To(Equal("start.cpp:19"))
			Expect(p.Name).To(BeEmpty())
			Expect(p.Message).To(Equal("starting Synnax Driver v0.50.6"))
		})

		It("Should parse a debug line", func() {
			p := log.ParseLine(
				"D20260208 14:34:21.000000 0x1fa2cec40 opc.cpp:12] connecting",
				"",
			)
			Expect(p.Level).To(Equal(byte('D')))
			Expect(p.Caller).To(Equal("opc.cpp:12"))
			Expect(p.Message).To(Equal("connecting"))
		})

		It("Should parse a warning line", func() {
			p := log.ParseLine(
				"W20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:50] something is off",
				"",
			)
			Expect(p.Level).To(Equal(byte('W')))
			Expect(p.Caller).To(Equal("rack.cpp:50"))
		})

		It("Should parse an error line", func() {
			p := log.ParseLine(
				"E20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:51] something broke",
				"",
			)
			Expect(p.Level).To(Equal(byte('E')))
			Expect(p.Caller).To(Equal("rack.cpp:51"))
		})

		It("Should parse a fatal line", func() {
			p := log.ParseLine(
				"F20260208 14:34:21.000000 0x1fa2cec40 rack.cpp:99] fatal crash",
				"",
			)
			Expect(p.Level).To(Equal(byte('F')))
			Expect(p.Caller).To(Equal("rack.cpp:99"))
		})

		It("Should keep a message that holds a closing bracket", func() {
			p := log.ParseLine(
				"E20260208 14:34:21.000000 0x1fa2cec40 login.cpp:39] failed to connect: [sy.unreachable] no route",
				"",
			)
			Expect(p.Caller).To(Equal("login.cpp:39"))
			Expect(p.Name).To(BeEmpty())
			Expect(p.Message).To(Equal(
				"failed to connect: [sy.unreachable] no route",
			))
		})

		It("Should parse a name that starts the message", func() {
			p := log.ParseLine(
				"I20260208 14:34:21.000000 0x1fa2cec40 task.cpp:12] [opc] read node [3]",
				"",
			)
			Expect(p.Name).To(Equal("opc"))
			Expect(p.Message).To(Equal("read node [3]"))
		})
	})

	Describe("bracketed format", func() {
		It("Should parse caller and name", func() {
			p := log.ParseLine("I [mock] [main.go] test message", "")
			Expect(p.Level).To(Equal(byte('I')))
			Expect(p.Caller).To(Equal("mock"))
			Expect(p.Name).To(Equal("main.go"))
			Expect(p.Message).To(Equal("test message"))
		})

		It("Should handle different level bytes", func() {
			p := log.ParseLine("E [mock] [main.go] error msg", "")
			Expect(p.Level).To(Equal(byte('E')))
			Expect(p.Message).To(Equal("error msg"))
		})
	})

	Describe("continuation lines", func() {
		It("Should use prevCaller when line has no brackets", func() {
			p := log.ParseLine("  priority scheduling: yes", "rack.cpp:33")
			Expect(p.Caller).To(Equal("rack.cpp:33"))
			Expect(p.Message).To(Equal("priority scheduling: yes"))
		})

		It("Should use empty caller when no prevCaller provided", func() {
			p := log.ParseLine("  some continuation", "")
			Expect(p.Caller).To(BeEmpty())
			Expect(p.Message).To(Equal("some continuation"))
		})
	})
})

var _ = Describe("Long lines", func() {
	const maxLineSize = 64 * 1024
	const prefix = "I [mock] [opc] "

	It("Should keep reading after a line longer than the read buffer", func() {
		r, w := io.Pipe()
		buffer := &bytes.Buffer{}
		core := zapcore.NewCore(
			zapcore.NewJSONEncoder(zap.NewDevelopmentEncoderConfig()),
			zapcore.Lock(zapcore.AddSync(buffer)),
			zapcore.DebugLevel,
		)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		done := make(chan struct{})
		go func() {
			defer close(done)
			log.PipeToLogger(r, logger, nil, nil, nil)
		}()
		written := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(written)
			MustSucceed(w.Write(
				[]byte(prefix + strings.Repeat("x", 200_000) + "\n"),
			))
			MustSucceed(w.Write([]byte(prefix + "after\n")))
			Expect(w.Close()).To(Succeed())
		}()
		Eventually(written).Should(BeClosed())
		Eventually(done).Should(BeClosed())
		Expect(buffer.String()).To(ContainSubstring(`"M":"after"`))
	})

	It("Should keep only the first maxLineSize bytes of a long line", func() {
		entries := pipeAndCollect(nil, nil, nil,
			prefix+strings.Repeat("x", 200_000)+"\n"+prefix+"after\n",
		)
		Expect(entries).To(HaveLen(2))
		Expect(entries[0]["M"]).To(HaveLen(maxLineSize - len(prefix)))
		Expect(entries[1]).To(HaveKeyWithValue("M", "after"))
	})

	It("Should log a long line with no trailing newline", func() {
		entries := pipeAndCollect(nil, nil, nil,
			prefix+strings.Repeat("x", 200_000),
		)
		Expect(entries).To(HaveLen(1))
		Expect(entries[0]["M"]).To(HaveLen(maxLineSize - len(prefix)))
	})

	It("Should not cut a line of exactly maxLineSize bytes", func() {
		msg := strings.Repeat("x", maxLineSize-len(prefix))
		entries := pipeAndCollect(nil, nil, nil, prefix+msg+"\n")
		Expect(entries).To(HaveLen(1))
		Expect(entries[0]).To(HaveKeyWithValue("M", msg))
	})
})

var _ = Describe("Logger caching", func() {
	It("Should produce correct N field for repeated module names", func() {
		entries := pipeAndCollect(nil, nil, nil,
			"I [mock] [opc] first message\n"+
				"I [mock] [opc] second message\n"+
				"I [mock] [opc] third message\n",
		)
		Expect(entries).To(HaveLen(3))
		for _, entry := range entries {
			Expect(entry).To(HaveKeyWithValue("N", "opc"))
		}
	})
})
