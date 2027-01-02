// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package alamos_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

var _ = Describe("Report", func() {
	Describe("NewReporter", func() {
		cfg := alamos.ReporterConfig{
			Filter: func(alamos.Environment, string) bool { return true },
		}

		It("Should refuse a config with no filter", func() {
			Expect(alamos.NewReporter()).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("filter")),
			))
		})

		It("Should keep the filter that a later config leaves out", func() {
			Expect(alamos.NewReporter(cfg, alamos.ReporterConfig{})).ToNot(BeNil())
		})

		It("Should give a child a reporter only when its parent has one", func() {
			reporter := MustSucceed(alamos.NewReporter(cfg))
			with := alamos.New("ins", alamos.WithReporter(reporter))
			Expect(with.Child("child").R).ToNot(BeNil())
			Expect(alamos.New("ins").Child("child").R).To(BeNil())
		})
	})

	Describe("ZapFields", func() {
		It("Should join the keys of nested reports with dots", func() {
			report := alamos.Report{
				"name": "core",
				"tls": alamos.Report{
					"enabled": true,
					"cert":    alamos.Report{"size": 2048},
				},
			}
			Expect(report.ZapFields()).To(ConsistOf(
				zap.String("name", "core"),
				zap.Bool("tls.enabled", true),
				zap.Int("tls.cert.size", 2048),
			))
		})

		It("Should give no field for an empty report", func() {
			Expect(alamos.Report(nil).ZapFields()).To(BeEmpty())
			Expect(alamos.Report{"tls": alamos.Report{}}.ZapFields()).To(BeEmpty())
		})
	})

	It("Should report the place of an instrumentation in the hierarchy", func() {
		Expect(alamos.New("core").Child("storage").Meta.Report()).To(Equal(
			alamos.Report{
				"key":          "storage",
				"path":         "core.storage",
				"service_name": "",
			},
		))
	})
})
