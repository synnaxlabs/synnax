// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"maps"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Upgrade repair", func() {
	var (
		svc   *http.Service
		tasks *tasktestutil.Tasks
		dev   string
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:      db,
			Channel: channelSvc,
			Status:  statusSvc,
			Stores:  svc.Stores(),
		}))
		dev = uuid.New().String()
		Expect(tasks.CreateDevice(ctx, dev)).To(Succeed())
	})

	// shipped returns a write config in the shape that a released Core stored.
	shipped := func(endpoint map[string]any) msgpack.EncodedJSON {
		ep := map[string]any{
			"key":          "ep",
			"method":       "POST",
			"path":         "/cmd",
			"headers":      []any{},
			"query_params": []any{},
			"channel":      map[string]any{"pointer": "/value", "json_type": "number"},
			"fields":       []any{},
		}
		maps.Copy(ep, endpoint)
		return msgpack.EncodedJSON{"device": dev, "endpoints": []any{ep}}
	}
	// sent returns the path of msg and each header and query parameter that it sends
	// with bindings, as "name: value" and "name=value".
	sent := func(
		msg icd.Message,
		bindings []icd.WriteBinding,
	) (path string, headers, query []string) {
		GinkgoHelper()
		Expect(msg.HTTP).ToNot(BeNil())
		values := make(map[icd.FieldKey]string)
		for _, b := range bindings {
			if v, ok := b.Variant.(icd.ValueWriteBinding); ok {
				values[v.Field] = as[icd.StringWriteValue](v.Value.Variant).Value
			}
		}
		headers, query = []string{}, []string{}
		for _, p := range msg.HTTP.Parameters {
			v, ok := values[p.Key]
			Expect(ok).To(BeTrue())
			if p.Location == icd.HTTPParameterLocationHeader {
				headers = append(headers, p.Name+": "+v)
			} else {
				query = append(query, p.Name+"="+v)
			}
		}
		return msg.HTTP.Path, headers, query
	}
	// importWrite imports a shipped write config as a new task, and returns its key
	// and the message and bindings of its endpoint.
	importWrite := func(
		ctx SpecContext,
		data msgpack.EncodedJSON,
	) (uuid.UUID, icd.Message, []icd.WriteBinding) {
		GinkgoHelper()
		normalized := MustSucceed(
			MustSucceed(svc.Write.Decode(ctx, 2, data)).Normalize(ctx, db),
		)
		key := MustSucceed(tasks.Create(ctx, svc.Write, normalized))
		var cfg http.WriteConfig
		Expect(MustSucceed(svc.Write.Read(ctx, db, key)).Unmarshal(&cfg)).
			To(Succeed())
		Expect(cfg.Endpoints).To(HaveLen(1))
		ep := cfg.Endpoints[0]
		msg := MustBeOK(retrieveICD(ctx, *ep.ICD).Message(ep.Message.Message))
		return key, msg, ep.Message.Bindings
	}
	// save saves the stored config of key again, as a new config.
	save := func(ctx SpecContext, key uuid.UUID) error {
		GinkgoHelper()
		_, err := svc.Write.Prepare(
			ctx, db, key, "Valve", MustSucceed(svc.Write.Read(ctx, db, key)),
		)
		return err
	}

	DescribeTable("Should repair a row that the Driver skipped or sent as is",
		func(
			ctx SpecContext,
			in map[string]any,
			path string,
			headers []string,
			query []string,
		) {
			key, msg, bindings := importWrite(ctx, shipped(in))
			gotPath, gotHeaders, gotQuery := sent(msg, bindings)
			Expect(gotPath).To(Equal(path))
			Expect(gotHeaders).To(Equal(headers))
			Expect(gotQuery).To(Equal(query))
			Expect(save(ctx, key)).To(Succeed())
		},
		Entry(
			"a header with no name",
			map[string]any{"headers": []any{
				map[string]any{"name": "", "value": "x"},
				map[string]any{"name": "Accept", "value": "json"},
			}},
			"/cmd",
			[]string{"Accept: json"},
			[]string{},
		),
		Entry(
			"a query parameter with no name",
			map[string]any{"query_params": []any{
				map[string]any{"parameter": "", "value": "1"},
			}},
			"/cmd",
			[]string{},
			[]string{},
		),
		Entry(
			"a query in the path",
			map[string]any{"path": "/cmd?a=1&units=si"},
			"/cmd",
			[]string{},
			[]string{"a=1", "units=si"},
		),
		Entry(
			"an unsorted query in the path",
			map[string]any{"path": "/cmd?units=si&a=1"},
			"/cmd",
			[]string{},
			[]string{"units=si", "a=1"},
		),
		Entry(
			"an encoded query in the path",
			map[string]any{"path": "/cmd?city=New%20York&tag=a%2Bb"},
			"/cmd",
			[]string{},
			[]string{"city=New York", "tag=a+b"},
		),
		Entry(
			"a query in the path that repeats a name",
			map[string]any{"path": "/cmd?a=2&b=3&a=1"},
			"/cmd",
			[]string{},
			[]string{"a=2", "b=3", "a=1"},
		),
		Entry(
			"a repeated query parameter",
			map[string]any{"query_params": []any{
				map[string]any{"parameter": "a", "value": "2"},
				map[string]any{"parameter": "a", "value": "1"},
			}},
			"/cmd",
			[]string{},
			[]string{"a=2", "a=1"},
		),
	)

	DescribeTable("Should import a row that could never have worked, and refuse "+
		"its next save",
		func(ctx SpecContext, in map[string]any, expected string) {
			key, _, _ := importWrite(ctx, shipped(in))
			Expect(save(ctx, key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(expected)),
			))
		},
		Entry(
			"a header name that is not a token",
			map[string]any{"headers": []any{
				map[string]any{"name": "X Key", "value": "1"},
			}},
			`header name "X Key" must be a token`,
		),
		Entry(
			"a header value with a line break",
			map[string]any{"headers": []any{
				map[string]any{"name": "Accept", "value": "a\r\nb"},
			}},
			"header value must not hold a control character",
		),
		Entry(
			"a query in the path with the name of a query parameter",
			map[string]any{
				"path": "/cmd?a=1",
				"query_params": []any{
					map[string]any{"parameter": "a", "value": "2"},
				},
			},
			"path must not hold a query",
		),
	)

	It("Should repair a shipped read config", func(ctx SpecContext) {
		data := msgpack.EncodedJSON{
			"device": dev,
			"rate":   1,
			"endpoints": []any{map[string]any{
				"key":          "ep",
				"method":       "GET",
				"path":         "/now?units=si",
				"headers":      []any{map[string]any{"name": "", "value": "x"}},
				"query_params": []any{},
				"fields":       []any{},
			}},
		}
		normalized := MustSucceed(
			MustSucceed(svc.Read.Decode(ctx, 2, data)).Normalize(ctx, db),
		)
		key := MustSucceed(tasks.Create(ctx, svc.Read, normalized))
		var cfg http.ReadConfig
		Expect(MustSucceed(svc.Read.Read(ctx, db, key)).Unmarshal(&cfg)).
			To(Succeed())
		ep := cfg.Endpoints[0]
		msg := MustBeOK(retrieveICD(ctx, *ep.ICD).Message(ep.Request.Message))
		path, headers, query := sent(msg, ep.Request.Bindings)
		Expect(path).To(Equal("/now"))
		Expect(headers).To(BeEmpty())
		Expect(query).To(Equal([]string{"units=si"}))
	})

	It("Should refuse to import a shipped read whose path keeps a query",
		func(ctx SpecContext) {
			data := msgpack.EncodedJSON{
				"device": dev,
				"rate":   1,
				"endpoints": []any{map[string]any{
					"key":          "ep",
					"method":       "GET",
					"path":         "/now?pretty",
					"headers":      []any{},
					"query_params": []any{},
					"fields":       []any{},
				}},
			}
			normalized := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, 2, data)).Normalize(ctx, db),
			)
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Clock", normalized)).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("path must not hold a query")),
			))
		},
	)

	DescribeTable("Should lower a shipped read rate above the maximum",
		func(ctx SpecContext, rate, want float64) {
			data := msgpack.EncodedJSON{
				"device":    dev,
				"rate":      rate,
				"endpoints": []any{},
			}
			normalized := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, 2, data)).Normalize(ctx, db),
			)
			Expect(normalized["rate"]).To(BeNumerically("==", want))
		},
		Entry("below the maximum", 20.0, 20.0),
		Entry("at the maximum", 10000.0, 10000.0),
		Entry("above the maximum", 50000.0, 10000.0),
	)
})
