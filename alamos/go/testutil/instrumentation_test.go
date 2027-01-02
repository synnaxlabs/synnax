// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"bytes"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Instrumentation", func() {
	It("Should attach a tracer when tracing is enabled", func() {
		ins := Instrumentation("test", InstrumentationConfig{Trace: new(true)})
		Expect(ins.T).ToNot(BeNil())
	})

	It("Should attach a reporter when reports are enabled", func() {
		ins := Instrumentation("test", InstrumentationConfig{Report: new(true)})
		Expect(ins.R).ToNot(BeNil())
	})

	Describe("ObservedInstrumentation", func() {
		It("Should capture log entries at the configured level", func() {
			ins, logs := ObservedInstrumentation(zapcore.InfoLevel)
			ins.L.Info("hello")
			Expect(logs.Len()).To(Equal(1))
			Expect(logs.All()[0].Message).To(Equal("hello"))
		})

		It("Should not capture entries below the configured level", func() {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			ins.L.Info("ignored")
			ins.L.Warn("captured")
			Expect(logs.Len()).To(Equal(1))
			Expect(logs.All()[0].Message).To(Equal("captured"))
		})

		It("Should return a non-zero instrumentation", func() {
			ins, _ := ObservedInstrumentation(zapcore.InfoLevel)
			Expect(ins.IsZero()).To(BeFalse())
		})
	})

	Describe("JSONInstrumentation", func() {
		It("Should write each entry as a line of JSON", func() {
			var out bytes.Buffer
			ins := JSONInstrumentation(&out)
			ins.L.Debug("one", zap.String("path", "/data"))
			ins.L.Error("two")
			Expect(strings.Split(out.String(), "\n")).To(HaveExactElements(
				And(
					ContainSubstring(`"level":"debug"`),
					ContainSubstring(`"msg":"one"`),
					ContainSubstring(`"path":"/data"`),
				),
				ContainSubstring(`"msg":"two"`),
				BeEmpty(),
			))
		})
	})

	Describe("PanicLogger", func() {
		It("Should return a non-zero instrumentation", func() {
			ins := PanicLogger()
			Expect(ins.IsZero()).To(BeFalse())
		})
	})
})
