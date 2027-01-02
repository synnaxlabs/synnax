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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	http "github.com/synnaxlabs/x/http/versions/v0"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// parameter is an open parameter of a request and the value that its endpoint binds.
type parameter struct {
	name     string
	location icdv1.HTTPParameterLocation
	value    string
	fallback *string
}

// parametersOf returns each parameter of the HTTP request of m, with the value that
// wm binds to it.
func parametersOf(m icdv1.Message, wm icdv1.WriteMessage) []parameter {
	GinkgoHelper()
	Expect(m.HTTP).ToNot(BeNil())
	values := make(map[icdv1.FieldKey]string)
	for _, b := range wm.Bindings {
		if vb, ok := b.Variant.(icdv1.ValueWriteBinding); ok {
			values[vb.Field] = as[icdv1.StringWriteValue](vb.Value.Variant).Value
		}
	}
	out := make([]parameter, 0, len(m.HTTP.Parameters))
	for _, p := range m.HTTP.Parameters {
		out = append(out, parameter{
			name:     p.Name,
			location: p.Location,
			value:    values[p.Key],
			fallback: p.Default,
		})
	}
	return out
}

// liftRead lifts the read endpoint ep, which reads one pressure field, and returns its
// request message, its reply, the write of its request, and the notes by path.
func liftRead(
	ctx context.Context,
	ep v4.ReadEndpoint,
) (icdv1.Message, icdv1.Message, icdv1.WriteMessage, map[string]string) {
	GinkgoHelper()
	ep.Key = "ep"
	ep.Fields = []v4.ReadField{field("p", 7, "/p")}
	cfg := MustSucceed(v5.MigrateReadConfig(
		ctx,
		v4.ReadConfig{Endpoints: []v4.ReadEndpoint{ep}},
	))
	notes := make(map[string]string)
	resolved, ok := MustSucceed2(v5.ResolveReadConfig(
		ctx, nil, channelsOf(nil), "Plant", &cfg,
		enumeration.NewPendingInterner().Intern,
		func(path, change string) { notes[path] = change },
	))
	Expect(ok).To(BeTrue())
	ic := resolved.ICD
	Expect(ic.Messages).To(HaveLen(2))
	Expect(cfg.Endpoints[0].Request).ToNot(BeNil())
	Expect(icd.Check(ic, nil)).To(BeEmpty())
	return ic.Messages[0], ic.Messages[1], *cfg.Endpoints[0].Request, notes
}

// noBody is the payload of a request with no body.
var noBody = icdv1.Payload{Variant: icdv1.TextPayload{Delimiter: ","}}

// contentType is the parameter that a text body gets, so the server gets the type
// that v0.62.1 sent.
var contentType = parameter{
	name:     "Content-Type",
	location: icdv1.HTTPParameterLocationHeader,
	fallback: new("application/json"),
}

// defaultOf returns the default of the JSON field f.
func defaultOf(f icdv1.JSONField) any {
	GinkgoHelper()
	switch v := f.Variant.(type) {
	case icdv1.StringJSONField:
		return *v.Default
	case icdv1.BooleanJSONField:
		return *v.Default
	case icdv1.IntegerJSONField:
		return *v.Default
	case icdv1.UnsignedJSONField:
		return *v.Default
	case icdv1.FloatJSONField:
		return *v.Default
	case icdv1.JSONJSONField:
		return "json " + *v.Default
	}
	Fail("unexpected field")
	return nil
}

var _ = Describe("Request lift", func() {
	It("Should make an idempotent request message that holds the method and the "+
		"path, and names the reply", func(ctx SpecContext) {
		request, reply, wm, notes := liftRead(ctx, v4.ReadEndpoint{
			Method: v4.MethodGet,
			Path:   "/status",
		})
		Expect(request.Name).To(Equal("GET /status"))
		Expect(reply.Name).To(Equal("GET /status response"))
		Expect(request.HTTP).To(Equal(&icdv1.HTTPRequest{
			Method:     http.MethodGet,
			Path:       "/status",
			Parameters: []icdv1.HTTPParameter{},
			Idempotent: true,
		}))
		Expect(request.Payload).To(Equal(noBody))
		Expect(request.Replies).To(Equal([]icdv1.MessageKey{reply.Key}))
		Expect(wm.Message).To(Equal(request.Key))
		Expect(wm.Bindings).To(BeEmpty())
		Expect(notes).To(BeEmpty())
	})

	It("Should make each header and query parameter an open parameter whose value the "+
		"endpoint binds", func(ctx SpecContext) {
		request, _, wm, _ := liftRead(ctx, v4.ReadEndpoint{
			Method: v4.MethodGet,
			Path:   "/status",
			Headers: []v4.Header{
				{Name: "Authorization", Value: "Bearer abc"},
				{Name: "X-Unit", Value: "7"},
			},
			QueryParams: []v4.QueryParam{
				{Parameter: "units", Value: "si"},
				{Parameter: "pretty", Value: ""},
			},
		})
		Expect(parametersOf(request, wm)).To(Equal([]parameter{
			{
				name:     "Authorization",
				location: icdv1.HTTPParameterLocationHeader,
				value:    "Bearer abc",
			},
			{name: "X-Unit", location: icdv1.HTTPParameterLocationHeader, value: "7"},
			{name: "units", location: icdv1.HTTPParameterLocationQuery, value: "si"},
			{name: "pretty", location: icdv1.HTTPParameterLocationQuery},
		}))
		for _, p := range request.HTTP.Parameters {
			Expect(p.Key).ToNot(BeZero())
		}
	})

	DescribeTable("Should repair the request as the Driver sent it",
		func(
			ctx SpecContext,
			ep v4.ReadEndpoint,
			path string,
			expected []parameter,
		) {
			ep.Method = v4.MethodGet
			request, _, wm, _ := liftRead(ctx, ep)
			Expect(request.HTTP.Path).To(Equal(path))
			Expect(parametersOf(request, wm)).To(Equal(expected))
		},
		Entry(
			"headers and query parameters with no name, and a header with no value",
			v4.ReadEndpoint{
				Path: "/now",
				Headers: []v4.Header{
					{Value: "x"},
					{Name: "X-Key"},
					{Name: "Accept", Value: "j"},
				},
				QueryParams: []v4.QueryParam{{Value: "1"}},
			},
			"/now",
			[]parameter{
				{
					name:     "Accept",
					location: icdv1.HTTPParameterLocationHeader,
					value:    "j",
				},
			},
		),
		Entry(
			"a second header, and a repeated query parameter",
			v4.ReadEndpoint{
				Path:    "/now",
				Headers: []v4.Header{{Name: "A", Value: "1"}, {Name: "A", Value: "2"}},
				QueryParams: []v4.QueryParam{
					{Parameter: "q", Value: "1"},
					{Parameter: "q", Value: "2"},
				},
			},
			"/now",
			[]parameter{
				{name: "A", location: icdv1.HTTPParameterLocationHeader, value: "1"},
				{name: "q", location: icdv1.HTTPParameterLocationQuery, value: "1"},
				{name: "q", location: icdv1.HTTPParameterLocationQuery, value: "2"},
			},
		),
		Entry(
			"a repeated name in the query of the path, after the query parameters",
			v4.ReadEndpoint{
				Path:        "/now?id=9&unit=c&id=7",
				QueryParams: []v4.QueryParam{{Parameter: "q", Value: "1"}},
			},
			"/now",
			[]parameter{
				{name: "q", location: icdv1.HTTPParameterLocationQuery, value: "1"},
				{name: "id", location: icdv1.HTTPParameterLocationQuery, value: "9"},
				{name: "unit", location: icdv1.HTTPParameterLocationQuery, value: "c"},
				{name: "id", location: icdv1.HTTPParameterLocationQuery, value: "7"},
			},
		),
		Entry(
			"an unsorted, encoded query in the path",
			v4.ReadEndpoint{Path: "/now?units=si&city=New%20York"},
			"/now",
			[]parameter{
				{
					name:     "units",
					location: icdv1.HTTPParameterLocationQuery,
					value:    "si",
				},
				{
					name:     "city",
					location: icdv1.HTTPParameterLocationQuery,
					value:    "New York",
				},
			},
		),
	)

	DescribeTable("Should leave in the path a query that a parameter cannot hold",
		func(ctx SpecContext, path string, params ...v4.QueryParam) {
			cfg := MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{
				Endpoints: []v4.ReadEndpoint{{
					Key:         "ep",
					Method:      v4.MethodGet,
					Path:        path,
					QueryParams: params,
				}},
			}))
			resolved, _ := MustSucceed2(v5.ResolveReadConfig(
				ctx, nil, channelsOf(nil), "Plant", &cfg,
				enumeration.NewPendingInterner().Intern,
				func(string, string) {},
			))
			ic := resolved.ICD
			Expect(ic.Messages[0].HTTP.Path).To(Equal(path))
			Expect(icd.Check(ic, nil)).To(ContainElement(
				MatchError(ContainSubstring("must not hold a query")),
			))
		},
		Entry("a name with no value", "/now?pretty"),
		Entry(
			"a name that a query parameter of the endpoint has",
			"/now?a=1&b=2",
			v4.QueryParam{Parameter: "a", Value: "3"},
		),
		Entry("a value that is not UTF-8", "/now?ort=M%FCnchen"),
		Entry("a name that is not UTF-8", "/now?%FF=1"),
	)

	DescribeTable("Should refuse a read request whose method v5 removed",
		func(ctx SpecContext, method v4.Method) {
			cfg := MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{
				Endpoints: []v4.ReadEndpoint{{
					Key:    "ep",
					Method: method,
					Path:   "/a",
					Fields: []v4.ReadField{field("p", 7, "/p")},
				}},
			}))
			Expect(v5.ResolveReadConfig(
				ctx, nil, channelsOf(nil), "Plant", &cfg,
				enumeration.NewPendingInterner().Intern,
				func(string, string) {},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"endpoints.0.method: invalid method: "+string(method),
				),
			))
			Expect(cfg.Inline).ToNot(BeNil())
		},
		Entry("TRACE", v4.MethodTrace),
		Entry("CONNECT", v4.MethodConnect),
	)

	It("Should percent-encode each brace of a path, which named no path parameter",
		func(ctx SpecContext) {
			request, _, _, notes := liftRead(ctx, v4.ReadEndpoint{
				Method: v4.MethodGet,
				Path:   "/items/{id}",
			})
			Expect(request.HTTP.Path).To(Equal("/items/%7Bid%7D"))
			Expect(request.HTTP.Parameters).To(BeEmpty())
			Expect(request.Name).To(Equal("GET /items/%7Bid%7D"))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.path",
				"each brace was percent-encoded, because a name in braces is a "+
					"path parameter",
			))
		},
	)

	It("Should make a method that is not valid GET, as the Driver sent it",
		func(ctx SpecContext) {
			request, _, _, notes := liftRead(ctx, v4.ReadEndpoint{Path: "/a"})
			Expect(request.HTTP.Method).To(Equal(http.MethodGet))
			Expect(request.Name).To(Equal("GET /a"))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.method",
				`method "" became GET, which the Driver sent for it`,
			))
		},
	)

	DescribeTable("Should drop the body of a method that sends none",
		func(ctx SpecContext, method v4.Method) {
			request, _, _, notes := liftRead(ctx, v4.ReadEndpoint{
				Method: method,
				Path:   "/a",
				Body:   `{"a":1}`,
			})
			Expect(request.Payload).To(Equal(noBody))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.body",
				"was dropped, because a "+string(method)+" request sends no body",
			))
		},
		Entry("GET", v4.MethodGet),
		Entry("HEAD", v4.MethodHead),
		Entry("DELETE", v4.MethodDelete),
	)

	It("Should send no body for an empty body", func(ctx SpecContext) {
		request, _, wm, notes := liftRead(ctx, v4.ReadEndpoint{
			Method: v4.MethodPost,
			Path:   "/a",
		})
		Expect(request.Payload).To(Equal(noBody))
		Expect(parametersOf(request, wm)).To(BeEmpty())
		Expect(notes).To(BeEmpty())
	})

	It("Should make each member of a JSON object a field whose default sends the same "+
		"value", func(ctx SpecContext) {
		request, _, wm, _ := liftRead(ctx, v4.ReadEndpoint{
			Method: v4.MethodPost,
			Path:   "/a",
			Body: `{"on": true, "n": -3, "big": 18446744073709551615, "f": 2.5, ` +
				`"e": 1e3, "z": 1.10, "s": "a\"b", "nul": null, "arr": [1, 2], ` +
				`"obj": {"a": 1}, "a/b": 0}`,
		})
		Expect(parametersOf(request, wm)).To(BeEmpty())
		fields := as[icdv1.JSONPayload](request.Payload.Variant).Fields
		pointers := make([]string, len(fields))
		defaults := make([]any, len(fields))
		for i, f := range fields {
			pointers[i], defaults[i] = f.Base().Pointer, defaultOf(f)
		}
		Expect(pointers).To(Equal([]string{
			"/on",
			"/n",
			"/big",
			"/f",
			"/e",
			"/z",
			"/s",
			"/nul",
			"/arr",
			"/obj",
			"/a~1b",
		}))
		Expect(defaults).To(Equal([]any{
			true,
			payload.Integer(-3),
			payload.Unsigned(18446744073709551615),
			payload.Float(2.5),
			"json 1e3",
			"json 1.10",
			`a"b`,
			"json null",
			"json [1, 2]",
			`json {"a": 1}`,
			payload.Integer(0),
		}))
	})

	DescribeTable("Should make a JSON value that is not an object one field at the "+
		"empty pointer",
		func(ctx SpecContext, body string, expected any) {
			request, _, _, _ := liftRead(ctx, v4.ReadEndpoint{
				Method: v4.MethodPut,
				Path:   "/a",
				Body:   body,
			})
			fields := as[icdv1.JSONPayload](request.Payload.Variant).Fields
			Expect(fields).To(HaveLen(1))
			Expect(fields[0].Base().Pointer).To(BeEmpty())
			Expect(fields[0].Base().Name).To(Equal("value"))
			Expect(defaultOf(fields[0])).To(Equal(expected))
		},
		Entry("a number", "42", payload.Integer(42)),
		Entry("a string", `"go"`, "go"),
		Entry("an array", `[1,"a"]`, `json [1,"a"]`),
	)

	DescribeTable("Should make a body that is not one JSON value the prefix of a text "+
		"message that sends the type that v0.62.1 sent",
		func(ctx SpecContext, body string) {
			request, _, wm, _ := liftRead(ctx, v4.ReadEndpoint{
				Method: v4.MethodPost,
				Path:   "/a",
				Body:   body,
			})
			Expect(request.Payload).To(Equal(icdv1.Payload{
				Variant: icdv1.TextPayload{Delimiter: ",", Prefix: body},
			}))
			Expect(parametersOf(request, wm)).To(Equal([]parameter{contentType}))
		},
		Entry("a form", "a=1&b=2"),
		Entry("XML", "<read/>"),
		Entry("an instrument command", "MEAS:VOLT?\n"),
		Entry("JSON that repeats a member name", `{"a":1,"a":2}`),
		Entry("JSON with text after it", `{"a":1} x`),
	)

	It("Should note two endpoints that send one text body", func(ctx SpecContext) {
		cfg := MustSucceed(v5.MigrateReadConfig(ctx, v4.ReadConfig{
			Endpoints: []v4.ReadEndpoint{
				{Key: "a", Method: v4.MethodPost, Path: "/a", Body: "READ"},
				{Key: "b", Method: v4.MethodPost, Path: "/b", Body: "READ"},
			},
		}))
		notes := make(map[string]string)
		resolved, _ := MustSucceed2(v5.ResolveReadConfig(
			ctx, nil, channelsOf(nil), "Plant", &cfg,
			enumeration.NewPendingInterner().Intern,
			func(path, change string) { notes[path] = change },
		))
		ic := resolved.ICD
		Expect(ic.Messages).To(HaveLen(4))
		Expect(notes).To(Equal(map[string]string{
			"endpoints.1.body": "is the body of endpoints.0 too, so the request " +
				"messages of both have one prefix",
		}))
	})

	DescribeTable(
		"Should drop the Content-Type headers that the message replaces",
		func(
			ctx SpecContext,
			method v4.Method,
			body string,
			header string,
			kept bool,
		) {
			request, _, wm, notes := liftRead(ctx, v4.ReadEndpoint{
				Method:  method,
				Path:    "/a",
				Body:    body,
				Headers: []v4.Header{{Name: header, Value: "text/plain"}},
			})
			names := lo.Map(
				parametersOf(request, wm),
				func(p parameter, _ int) string { return p.name },
			)
			if kept {
				Expect(names).To(ContainElement(header))
				Expect(notes).To(BeEmpty())
				return
			}
			Expect(names).ToNot(ContainElement(header))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.headers",
				"header "+header+" was dropped, because the message sets the content "+
					"type",
			))
		},
		Entry(
			"that exact spelling with no body",
			v4.MethodGet,
			"",
			"Content-Type",
			false,
		),
		Entry(
			"another letter case with no body, which v0.62.1 sent",
			v4.MethodPost, "", "content-type", true,
		),
		Entry(
			"that exact spelling beside a JSON body",
			v4.MethodPost, `{"a":1}`, "Content-Type", false,
		),
		Entry(
			"another letter case beside a JSON body",
			v4.MethodPost, `{"a":1}`, "CONTENT-TYPE", false,
		),
		Entry(
			"another letter case beside a text body",
			v4.MethodPost, "a=1", "content-type", false,
		),
	)
})

var _ = Describe("Write request lift", func() {
	It("Should give each message the HTTP request of its endpoint, with a value "+
		"binding for each header and query parameter", func(ctx SpecContext) {
		old := storedWriteConfig()
		old.Endpoints[0].QueryParams = []v4.QueryParam{{Parameter: "unit", Value: "3"}}
		ic, cfg, _ := resolveWrite(ctx, old, setpoint)
		msg := ic.Messages[0]
		Expect(msg.HTTP.Method).To(Equal(http.MethodPut))
		Expect(msg.HTTP.Path).To(Equal("/setpoint"))
		Expect(msg.HTTP.Idempotent).To(BeFalse())
		wm := *cfg.Endpoints[0].Message
		Expect(
			wm.Bindings[0].Variant,
		).To(BeAssignableToTypeOf(icdv1.ChannelWriteBinding{}))
		Expect(parametersOf(msg, wm)).To(Equal([]parameter{
			{
				name:     "Accept",
				location: icdv1.HTTPParameterLocationHeader,
				value:    "application/json",
			},
			{name: "unit", location: icdv1.HTTPParameterLocationQuery, value: "3"},
		}))
		Expect(ic.Messages[1].HTTP.Method).To(Equal(http.MethodPost))
		Expect(ic.Messages[1].HTTP.Path).To(Equal("/valve"))
		Expect(icd.Check(ic, nil)).To(BeEmpty())
	})

	It(
		"Should drop each Content-Type header in any letter case",
		func(ctx SpecContext) {
			old := storedWriteConfig()
			old.Endpoints[0].Headers = []v4.Header{
				{Name: "content-type", Value: "text/plain"},
				{Name: "Accept", Value: "application/json"},
			}
			ic, _, notes := resolveWrite(ctx, old, setpoint)
			Expect(ic.Messages[0].HTTP.Parameters).To(HaveExactElements(
				HaveField("Name", "Accept"),
			))
			Expect(notes).To(HaveKeyWithValue(
				"endpoints.0.headers",
				"header content-type was dropped, because the message sets the content type",
			))
		},
	)

	It("Should move a query in the path into the parameters", func(ctx SpecContext) {
		old := storedWriteConfig()
		old.Endpoints[0].Path = "/cmd?id=7"
		ic, cfg, _ := resolveWrite(ctx, old, setpoint)
		Expect(ic.Messages[0].Name).To(Equal("PUT /cmd"))
		Expect(ic.Messages[0].HTTP.Path).To(Equal("/cmd"))
		Expect(
			parametersOf(ic.Messages[0], *cfg.Endpoints[0].Message),
		).To(ContainElement(
			parameter{
				name:     "id",
				location: icdv1.HTTPParameterLocationQuery,
				value:    "7",
			},
		))
	})
})
