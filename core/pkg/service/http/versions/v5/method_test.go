// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	http "github.com/synnaxlabs/x/http/versions/v0"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Method", func() {
	DescribeTable("Should accept a supported method",
		func(m http.Method) { Expect(m.IsValid()).To(BeTrue()) },
		Entry("QUERY", http.MethodQuery),
		Entry("GET", http.MethodGet),
		Entry("PATCH", http.MethodPatch),
	)

	DescribeTable("Should refuse a removed method",
		func(m http.Method) { Expect(m.IsValid()).To(BeFalse()) },
		Entry("TRACE", http.Method("TRACE")),
		Entry("CONNECT", http.Method("CONNECT")),
	)

	It("Should refuse a staged read endpoint that uses TRACE", func() {
		Expect(v5.InlineEndpoint{Method: "TRACE"}.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("method")),
		))
	})

	It("Should refuse a staged write endpoint that uses CONNECT", func() {
		Expect(v5.InlineWriteEndpoint{Method: "CONNECT"}.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("method")),
		))
	})
})

var _ = Describe("MigrateWriteConfig", func() {
	It("Should keep the endpoints and stage their requests", func(ctx SpecContext) {
		old := v4.WriteConfig{
			Device: "dev",
			Endpoints: []v4.WriteEndpoint{{
				Key:         "ep",
				Method:      v4.MethodPut,
				Path:        "/valve",
				Headers:     []v4.Header{{Name: "X-Unit", Value: "7"}},
				QueryParams: []v4.QueryParam{{Parameter: "mode", Value: "fast"}},
			}},
		}
		cfg := MustSucceed(v5.MigrateWriteConfig(ctx, old))
		Expect(cfg.Device).To(HaveValue(Equal(device.TypedKey("dev"))))
		Expect(cfg.Endpoints).To(ConsistOf(v5.WriteEndpoint{Key: "ep"}))
		Expect(cfg.Inline).ToNot(BeNil())
		Expect(cfg.Inline.Endpoints).To(HaveLen(1))
		staged := cfg.Inline.Endpoints[0]
		Expect(staged.Method).To(Equal(http.MethodPut))
		Expect(staged.Path).To(Equal("/valve"))
		Expect(staged.Headers).To(Equal([]http.Header{{Name: "X-Unit", Value: "7"}}))
		Expect(staged.QueryParams).
			To(Equal([]http.QueryParam{{Parameter: "mode", Value: "fast"}}))
	})

	It("Should keep only the key and the disabled flag of an endpoint",
		func(ctx SpecContext) {
			ep := MustSucceed(v5.MigrateWriteEndpoint(ctx, v4.WriteEndpoint{
				Key:      "ep",
				Method:   v4.MethodPatch,
				Disabled: true,
			}))
			Expect(ep).To(Equal(v5.WriteEndpoint{Key: "ep", Disabled: true}))
		},
	)

	It("Should store the shape that v4 stored under the same table name", func() {
		Expect(v5.WriteConfig{}.CustomTypeName()).
			To(Equal(v4.WriteConfig{}.CustomTypeName()))
	})
})

var _ = Describe("Removed method quarantine", func() {
	var (
		db   *gorp.DB
		ins  alamos.Instrumentation
		logs *observer.ObservedLogs
	)
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		ins = alamos.New("test", alamos.WithLogger(MustSucceed(alamos.NewLogger(
			alamos.LoggerConfig{ZapLogger: zap.New(core)},
		))))
	})
	warned := func() []any {
		return lo.Map(
			logs.FilterMessage(
				"quarantined an HTTP endpoint that uses a removed method",
			).All(),
			func(e observer.LoggedEntry, _ int) any {
				return e.ContextMap()["endpoint"]
			},
		)
	}
	migrate := func(ctx SpecContext, namespace string, m gorp.Migration) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: ins,
			DB:              db,
			Namespace:       namespace,
			Migrations:      []gorp.Migration{m},
		})).To(Succeed())
	}

	It("Should move each read endpoint that uses TRACE or CONNECT to quarantine",
		func(ctx SpecContext) {
			old := v4.ReadConfig{Key: uuid.New(), Endpoints: []v4.ReadEndpoint{
				{Key: "trace", Method: v4.MethodTrace, Path: "/echo"},
				{Key: "get", Method: v4.MethodGet},
				{Key: "connect", Method: v4.MethodConnect},
			}}
			Expect(gorp.WrapWriter[uuid.UUID, *v4.ReadConfig](db).Set(ctx, &old)).
				To(Succeed())
			migrate(ctx, "http_read_config", v5.ReadMigration)
			var cfg v5.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v5.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *v5.ReadConfig](old.Key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			Expect(cfg.Endpoints[0].Key).To(Equal("get"))
			b, closer := MustSucceed2(db.Get(v5.QuarantinedReadEndpointsKVKey(old.Key)))
			var staged []v4.ReadEndpoint
			Expect(json.Unmarshal(b, &staged)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(staged).To(HaveLen(2))
			Expect(staged[0].Key).To(Equal("trace"))
			Expect(staged[0].Method).To(Equal(v4.MethodTrace))
			Expect(staged[0].Path).To(Equal("/echo"))
			Expect(staged[1].Key).To(Equal("connect"))
			Expect(warned()).To(ConsistOf("trace", "connect"))
		},
	)

	It("Should move each write endpoint that uses TRACE or CONNECT to quarantine",
		func(ctx SpecContext) {
			old := v4.WriteConfig{
				Key: uuid.New(),
				Endpoints: []v4.WriteEndpoint{
					{Key: "post", Method: v4.MethodPost},
					{Key: "trace", Method: v4.MethodTrace},
				},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *v4.WriteConfig](db).Set(ctx, &old)).
				To(Succeed())
			migrate(ctx, "http_write_config", v5.WriteMigration)
			var cfg v5.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v5.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *v5.WriteConfig](old.Key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			Expect(cfg.Endpoints[0].Key).To(Equal("post"))
			b, closer := MustSucceed2(
				db.Get(v5.QuarantinedWriteEndpointsKVKey(old.Key)),
			)
			var staged []v4.WriteEndpoint
			Expect(json.Unmarshal(b, &staged)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(staged).To(HaveLen(1))
			Expect(staged[0].Key).To(Equal("trace"))
			Expect(staged[0].Method).To(Equal(v4.MethodTrace))
			Expect(warned()).To(ConsistOf("trace"))
		},
	)

	It("Should stage nothing when no endpoint uses a removed method",
		func(ctx SpecContext) {
			old := v4.ReadConfig{Key: uuid.New(), Endpoints: []v4.ReadEndpoint{
				{Key: "get", Method: v4.MethodGet},
			}}
			Expect(gorp.WrapWriter[uuid.UUID, *v4.ReadConfig](db).Set(ctx, &old)).
				To(Succeed())
			migrate(ctx, "http_read_config", v5.ReadMigration)
			Expect(db.Get(v5.QuarantinedReadEndpointsKVKey(old.Key))).
				Error().To(MatchError(query.ErrNotFound))
			Expect(warned()).To(BeEmpty())
		},
	)
})
