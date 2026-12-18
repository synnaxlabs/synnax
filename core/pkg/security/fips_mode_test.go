// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("ResolveFIPSMode", func() {
	var (
		ins  alamos.Instrumentation
		logs *observer.ObservedLogs
	)
	BeforeEach(func() {
		var core zapcore.Core
		core, logs = observer.New(zapcore.InfoLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		ins = alamos.New("security", alamos.WithLogger(logger))
	})
	system := func(on bool) func() (bool, error) {
		return func() (bool, error) { return on, nil }
	}
	const conflictMsg = "will not start with --fips=false"

	DescribeTable(
		"Should follow the setting and the operating system",
		func(setting *bool, on, want, conflict bool) {
			Expect(security.ResolveFIPSMode(ins, setting, system(on))).To(Equal(want))
			Expect(logs.FilterMessageSnippet(conflictMsg).All()).
				To(HaveLen(map[bool]int{true: 1, false: 0}[conflict]))
		},
		Entry("system on, not set", nil, true, true, false),
		Entry("system on, true", new(true), true, true, false),
		Entry("system on, false", new(false), true, true, true),
		Entry("system off, true", new(true), false, true, false),
		Entry("system off, not set", nil, false, false, false),
		Entry("system off, false", new(false), false, false, false),
	)

	It("Should warn and follow the setting when the system read fails", func() {
		failed := func() (bool, error) { return false, errors.New("no registry") }
		Expect(security.ResolveFIPSMode(ins, new(true), failed)).To(BeTrue())
		Expect(security.ResolveFIPSMode(ins, nil, failed)).To(BeFalse())
		Expect(logs.FilterMessageSnippet("failed to read the FIPS mode").All()).
			To(HaveLen(2))
	})
})

var _ = Describe("SystemFIPS", func() {
	It("Should read the FIPS mode of this computer", func() {
		_, err := security.SystemFIPS()
		Expect(err).ToNot(HaveOccurred())
	})
})
