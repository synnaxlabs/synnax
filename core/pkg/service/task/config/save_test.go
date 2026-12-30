// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore modbusversions

package config_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	modbusversions "github.com/synnaxlabs/synnax/pkg/service/modbus/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ValidateSave", func() {
	type serviceConfig = config.ServiceConfig[modbus.ReadConfig, *modbus.ReadConfig]
	const message = "stream_rate: must be less than or equal to the sample rate"
	var (
		refused = SatisfyAll(MatchError(validate.ErrValidation), MatchError(message))
		// broken breaks the rule, and passes ValidateEntry.
		broken = msgpack.EncodedJSON{"sample_rate": 2, "stream_rate": 5}
		svc    *config.Service[modbus.ReadConfig, *modbus.ReadConfig]
		tasks  *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(config.OpenService(ctx, serviceConfig{
			DB:            db,
			Type:          "modbus_read",
			Ladder:        modbusversions.ReadConfigLadder,
			SetEntryKey:   (*modbus.ReadConfig).SetKey,
			PatchEntry:    (*modbus.ReadConfig).Patch,
			HashEntry:     (*modbus.ReadConfig).HashContent,
			ValidateEntry: (*modbus.ReadConfig).Validate,
			ValidateSave:  (*modbus.ReadConfig).ValidateSave,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: []config.Store{svc},
		}))
	})
	set := func(value any, path ...string) patch.Cursor {
		GinkgoHelper()
		return MustSucceed(patch.Begin(patch.Set{
			Path: append([]string{"config"}, path...), Value: value,
		})).Next()
	}

	It("Should refuse a config that Prepare gets", func(ctx SpecContext) {
		Expect(svc.Prepare(ctx, db, uuid.New(), "", broken)).Error().To(refused)
	})

	It("Should run after ValidateEntry", func(ctx SpecContext) {
		Expect(svc.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
			"sample_rate": 0, "stream_rate": 5,
		})).Error().To(MatchError("sample_rate: must be greater than 0"))
	})

	It("Should not run on a config that Convert gets", func(ctx SpecContext) {
		rec := MustSucceed(svc.Convert(ctx, db, uuid.New(), "", broken))
		Expect(MustSucceed(rec.Data())).To(SatisfyAll(
			HaveKeyWithValue("sample_rate", BeNumerically("==", 2)),
			HaveKeyWithValue("stream_rate", BeNumerically("==", 5)),
		))
	})

	It("Should let Convert return an error of ValidateEntry", func(ctx SpecContext) {
		Expect(svc.Convert(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
			"sample_rate": 0, "stream_rate": 5,
		})).Error().To(MatchError("sample_rate: must be greater than 0"))
	})

	It("Should stay on a config that another one without it overrides", func() {
		base := serviceConfig{ValidateSave: (*modbus.ReadConfig).ValidateSave}
		merged := base.Override(serviceConfig{Type: "modbus_read"})
		Expect(merged.ValidateSave).ToNot(BeNil())
		var c modbus.ReadConfig
		c.SampleRate, c.StreamRate = 2, 5
		Expect(merged.ValidateSave(&c)).To(refused)
	})

	It("Should refuse an edit that adds a break", func(ctx SpecContext) {
		key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{}))
		Expect(svc.Edit(ctx, db, key, "", []patch.Cursor{set(2, "sample_rate")})).
			Error().To(refused)
	})

	Describe("Edit of a stored record that breaks the rule", func() {
		var key uuid.UUID
		BeforeEach(func(ctx SpecContext) {
			key = MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{}))
			rec := MustSucceed(svc.Convert(ctx, db, key, "", broken))
			Expect(rec.Write(ctx, db)).To(Succeed())
		})

		DescribeTable("Should keep the break when no field of the rule changes",
			func(ctx SpecContext, value any, path ...string) {
				rec, _ := MustSucceed2(svc.Edit(
					ctx, db, key, "", []patch.Cursor{set(value, path...)},
				))
				Expect(MustSucceed(rec.Data())).To(SatisfyAll(
					HaveKeyWithValue("data_saving_disabled", true),
					HaveKeyWithValue("sample_rate", BeNumerically("==", 2)),
					HaveKeyWithValue("stream_rate", BeNumerically("==", 5)),
				))
			},
			Entry("in an edit of another field", true, "data_saving_disabled"),
			Entry("in an edit of the whole config", map[string]any{
				"data_saving_disabled": true, "sample_rate": 2, "stream_rate": 5,
			}),
		)

		DescribeTable(
			"Should refuse an edit of a field of the rule that leaves a break",
			func(ctx SpecContext, value any, path string) {
				Expect(svc.Edit(ctx, db, key, "", []patch.Cursor{
					set(true, "data_saving_disabled"), set(value, path),
				})).Error().To(refused)
			},
			Entry("on the field of the error", 4, "stream_rate"),
			Entry("on the field that bounds it, for the worse", 1, "sample_rate"),
			Entry("on the field that bounds it, for the better", 3, "sample_rate"),
		)

		DescribeTable("Should take an edit that ends the break",
			func(ctx SpecContext, value any, path string) {
				rec, _ := MustSucceed2(svc.Edit(
					ctx, db, key, "", []patch.Cursor{set(value, path)},
				))
				Expect(MustSucceed(rec.Data())).
					To(HaveKeyWithValue(path, BeNumerically("==", value)))
			},
			Entry("on the field of the error", 1, "stream_rate"),
			Entry("on the field that bounds it", 10, "sample_rate"),
		)

		It("Should refuse the stored config when Prepare gets it", func(
			ctx SpecContext,
		) {
			stored := MustSucceed(svc.Read(ctx, db, key))
			Expect(svc.Prepare(ctx, db, key, "", stored)).Error().To(refused)
		})
	})
})
