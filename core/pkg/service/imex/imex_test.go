// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// wirePayload is the shape used by the envelope-level tests to exercise Decode and
// Encode through the flat wire format. Tag-driven Encode keys the body in lowercase;
// Decode reads the same keys back via the json tags.
type wirePayload struct {
	Name string `json:"name"`
	Foo  int    `json:"foo"`
	Bar  string `json:"bar,omitempty"`
}

// bodyExported is a resource whose portable body differs from its stored shape.
type bodyExported struct {
	Secret string `json:"secret"`
}

// portableBody is the shape bodyExported serializes as.
type portableBody struct {
	Name  string `json:"name"`
	Shape string `json:"shape"`
}

func (bodyExported) ExportBody() any {
	return portableBody{Name: "portable", Shape: "portable"}
}

// tag is a value that tagWriter writes as a string and tagReader reads back.
type tag int

type tagged struct {
	Name string `json:"name"`
	Tag  tag    `json:"tag"`
}

var (
	tagWriter = json.WithMarshalers(json.MarshalToFunc(
		func(enc *jsontext.Encoder, t tag) error {
			return enc.WriteToken(jsontext.String(fmt.Sprintf("tag-%d", t)))
		},
	))
	tagReader = json.WithUnmarshalers(json.UnmarshalFromFunc(
		func(dec *jsontext.Decoder, t *tag) error {
			tok, err := dec.ReadToken()
			if err != nil {
				return err
			}
			_, err = fmt.Sscanf(tok.String(), "tag-%d", (*int)(t))
			return err
		},
	))
)

var _ = Describe("ImEx", func() {
	Describe("Envelope", func() {
		Describe("UnmarshalJSONFrom", func() {
			It(
				"Should extract promoted headers and retain the body for typed decode",
				func() {
					src := []byte(`{"version":54,"type":"log","name":"n","foo":1}`)
					var env imex.Envelope
					Expect(json.Unmarshal(src, &env)).To(Succeed())
					Expect(env.Version).To(Equal(imex.Version(54)))
					Expect(env.Type).To(Equal("log"))
					Expect(env.Name).To(Equal("n"))
					p := MustSucceed(env.Decode[wirePayload]())
					Expect(p.Foo).To(Equal(1))
					Expect(p.Name).To(Equal("n"))
				},
			)

			DescribeTable("Should read a version of zero",
				func(src string) {
					var env imex.Envelope
					Expect(json.Unmarshal([]byte(src), &env)).To(Succeed())
					Expect(env.Version).To(Equal(imex.Version(0)))
				},
				Entry("from a stamped zero header", `{"version":0,"foo":1}`),
				Entry("from an absent header", `{"type":"arc","name":"n"}`),
			)

			It("Should accept a legacy N.0.0 version string", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":"4.0.0","type":"log","name":"n"}`), &env,
				)).To(Succeed())
				Expect(env.Version).To(Equal(imex.Version(4)))
			})

			It("Should reject a version string with non-zero minor or patch", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`{"version":"1.2.3"}`), &env)).To(
					MatchError(ContainSubstring("only N.0.0")),
				)
			})

			It(
				"Should reject a version string with a non-numeric major component",
				func() {
					var env imex.Envelope
					Expect(json.Unmarshal([]byte(`{"version":"one.0.0"}`), &env)).To(
						MatchError(ContainSubstring("invalid version major")),
					)
				},
			)

			It("Should reject a negative numeric version", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`{"version":-1}`), &env)).To(
					MatchError(ContainSubstring("invalid version number")),
				)
			})

			It(
				"Should reject a version string with more than three dot-separated parts",
				func() {
					var env imex.Envelope
					Expect(json.Unmarshal([]byte(`{"version":"1.0.0.0"}`), &env)).To(
						MatchError(ContainSubstring("expected N.0.0")),
					)
				},
			)

			It("Should error when version is neither number nor string", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`{"version":[1,2,3]}`), &env)).To(
					MatchError(ContainSubstring("must be a number or semver string")),
				)
			})

			It("Should error when type is not a string", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`{"type":5}`), &env)).To(SatisfyAll(
					MatchError(ContainSubstring("string")),
					MatchError(ContainSubstring("validation error")),
				))
			})

			It("Should error when name is not a string", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":1,"type":"log","name":[]}`), &env,
				)).To(MatchError(ContainSubstring("name must be a string")))
			})

			It("Should reject a null payload", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`null`), &env)).To(
					MatchError(ContainSubstring("envelope must be a JSON object")),
				)
			})

			It("Should reject a duplicate object name", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":1,"name":"a","name":"b"}`), &env,
				)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("duplicate object member name")),
				))
			})

			// Consoles before v0.57 exported with JSON.stringify, which writes a lone
			// surrogate as an escape.
			It("Should replace a lone surrogate a v0.56 Console exported", func() {
				var env imex.Envelope
				Expect(imex.Codec.Decode([]byte(
					`{"version":1,"type":"log","name":"Tank \ud83d level"}`,
				), &env)).To(Succeed())
				Expect(env.Name).To(Equal("Tank \uFFFD level"))
				p := MustSucceed(env.Decode[struct {
					Name string `json:"name"`
				}]())
				Expect(p.Name).To(Equal("Tank \uFFFD level"))
			})

			It("Should replace invalid UTF-8", func() {
				var env imex.Envelope
				Expect(imex.Codec.Decode(
					[]byte("{\"version\":1,\"name\":\"\xff\"}"), &env,
				)).To(Succeed())
				Expect(env.Name).To(Equal("\uFFFD"))
			})

			It("Should reject a duplicate object name", func() {
				var env imex.Envelope
				Expect(imex.Codec.Decode(
					[]byte(`{"version":1,"name":"a","name":"b"}`), &env,
				)).To(MatchError(ContainSubstring("failed to decode")))
			})

			It("Should accept an envelope without a type", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":1,"name":"n"}`), &env,
				)).To(Succeed())
				Expect(env.Type).To(BeEmpty())
			})

			It("Should accept an envelope without a name", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":1,"type":"log"}`), &env,
				)).To(Succeed())
				Expect(env.Name).To(BeEmpty())
			})

			It("Should error when the input is a bare JSON number", func() {
				var env imex.Envelope
				Expect(json.Unmarshal([]byte(`34`), &env)).To(
					MatchError(ContainSubstring("unmarshal JSON number")),
				)
			})

			It(
				"Should preserve int64 precision on payload values past 2^53",
				func() {
					// 1700000000000000000 is roughly a current Unix nanosecond
					// timestamp, well past float64's 53-bit mantissa
					// (9007199254740992). The previous float64-based decode lost the
					// low-order bits; capturing raw bytes preserves them all the way to
					// the typed decode.
					const big int64 = 1700000000000000000
					src := []byte(
						`{"version":1,"type":"log","name":"n","ts":1700000000000000000}`,
					)
					var env imex.Envelope
					Expect(json.Unmarshal(src, &env)).To(Succeed())
					type tsPayload struct {
						TS int64 `json:"ts"`
					}
					p := MustSucceed(env.Decode[tsPayload]())
					Expect(p.TS).To(Equal(big))
				},
			)
		})

		Describe("MarshalJSONTo", func() {
			It(
				"Should emit the body built by Encode, with headers at the top level",
				func() {
					env := imex.Envelope{Version: 54, Type: "log"}
					Expect(
						env.Encode(wirePayload{Name: "n", Foo: 1, Bar: "x"}),
					).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round["version"]).To(BeNumerically("==", 54))
					Expect(round["type"]).To(Equal("log"))
					Expect(round["name"]).To(Equal("n"))
					Expect(round["foo"]).To(BeNumerically("==", 1))
					Expect(round["bar"]).To(Equal("x"))
				},
			)

			It(
				"Should emit markup literally, leaving escaping to the encoder",
				func() {
					env := imex.Envelope{Version: 1, Type: "log"}
					Expect(
						env.Encode(wirePayload{Name: "n", Bar: `<svg id="a"/>`}),
					).To(Succeed())
					Expect(string(MustSucceed(
						json.Marshal(env, jsontext.EscapeForHTML(false)),
					))).To(ContainSubstring(`"<svg id=\"a\"/>"`))
					Expect(string(MustSucceed(
						json.Marshal(env, jsontext.EscapeForHTML(true)),
					))).To(ContainSubstring(`"\u003csvg id=\"a\"/\u003e"`))
				},
			)

			It(
				"Should error when marshaling a hand-constructed envelope with no body",
				func() {
					// Hand-constructed envelopes have a nil body. The marshaler refuses
					// rather than silently emitting JSON null, so a service that
					// accidentally returns an empty Envelope surfaces the bug at the
					// transport boundary rather than over the wire.
					env := imex.Envelope{Version: 1, Type: "log", Name: "n"}
					Expect(json.MarshalWrite(io.Discard, env)).
						To(MatchError(ContainSubstring("envelope has no body")))
				},
			)
		})

		Describe("Fixed bytes", func() {
			type base struct {
				Version int    `json:"version"`
				Name    string `json:"name"`
				Zulu    int    `json:"zulu"`
			}
			type inner struct {
				Beta  int `json:"beta"`
				Alpha int `json:"alpha"`
			}
			type resource struct {
				base

				Key    string           `json:"key"`
				Mike   map[string]inner `json:"mike"`
				Type   string           `json:"type"`
				Absent *int             `json:"absent,omitzero"`
				Alpha  []inner          `json:"alpha"`
			}
			// build returns a resource whose maps are built anew, since the order of
			// a Go map differs between two reads.
			build := func() resource {
				mike := make(map[string]inner)
				for _, name := range []string{"t", "c", "x", "a", "m", "q", "f"} {
					mike[name] = inner{Beta: 2, Alpha: 1}
				}
				return resource{
					Version: 99, Name: "n", Zulu: 1,
					Key:   "k",
					Type:  "log",
					Mike:  mike,
					Alpha: []inner{{Beta: 4, Alpha: 3}},
				}
			}
			const file = `{"version":3,"type":"log","name":"n","zulu":1,"mike":{` +
				`"a":{"beta":2,"alpha":1},"c":{"beta":2,"alpha":1},` +
				`"f":{"beta":2,"alpha":1},"m":{"beta":2,"alpha":1},` +
				`"q":{"beta":2,"alpha":1},"t":{"beta":2,"alpha":1},` +
				`"x":{"beta":2,"alpha":1}},"alpha":[{"beta":4,"alpha":3}]}`

			It("Should write the headers, then the fields as declared", func() {
				env := imex.Envelope{Version: 3}
				Expect(env.Encode(build())).To(Succeed())
				Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(file))
			})

			It("Should write the same bytes for the same resource", func() {
				for range 20 {
					env := imex.Envelope{Version: 3}
					Expect(env.Encode(build())).To(Succeed())
					frozen := MustSucceed(env.Freeze())
					Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(file))
					Expect(string(MustSucceed(json.Marshal(frozen)))).To(Equal(file))
				}
			})

			It("Should sort the fields of a map body by name", func() {
				env := imex.Envelope{Version: 3, Type: "task", Name: "n"}
				Expect(env.Encode(map[string]any{
					"zulu":  1,
					"alpha": map[string]any{"d": 4, "b": 2, "a": 1, "c": 3},
					"mike":  2,
				})).To(Succeed())
				Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(
					`{"version":3,"type":"task","name":"n",` +
						`"alpha":{"a":1,"b":2,"c":3,"d":4},"mike":2,"zulu":1}`,
				))
			})
		})

		Describe("Freeze", func() {
			It("Should write the body with the options", func() {
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(tagged{Name: "n", Tag: 7})).To(Succeed())
				env = MustSucceed(env.Freeze(tagWriter))
				Expect(json.Marshal(env)).To(MatchJSON(
					`{"version":1,"type":"log","name":"n","tag":"tag-7"}`,
				))
			})

			It("Should leave out the fields that Encode omits", func() {
				type holder struct {
					Name string   `json:"name"`
					Tags []tagged `json:"tags"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(
					holder{Name: "n", Tags: []tagged{{Name: "t", Tag: 7}}},
					"tags.*.name",
				)).To(Succeed())
				env = MustSucceed(env.Freeze(tagWriter))
				Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(
					`{"version":1,"type":"log","name":"n","tags":[{"tag":"tag-7"}]}`,
				))
			})

			It("Should run the options once, when it freezes", func() {
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(tagged{Name: "n", Tag: 7})).To(Succeed())
				calls := 0
				counting := json.WithMarshalers(json.MarshalToFunc(
					func(enc *jsontext.Encoder, t tag) error {
						calls++
						return enc.WriteToken(jsontext.String(fmt.Sprintf("tag-%d", t)))
					},
				))
				env = MustSucceed(env.Freeze(counting))
				Expect(json.Marshal(env)).To(MatchJSON(
					`{"version":1,"type":"log","name":"n","tag":"tag-7"}`,
				))
				Expect(json.Marshal(env)).To(MatchJSON(
					`{"version":1,"type":"log","name":"n","tag":"tag-7"}`,
				))
				Expect(calls).To(Equal(1))
			})

			It("Should error on an envelope with no body", func() {
				env := imex.Envelope{Version: 1, Type: "log", Name: "n"}
				Expect(env.Freeze(tagWriter)).Error().
					To(MatchError(ContainSubstring("envelope has no body")))
			})
		})

		Describe("WithDecodeOptions", func() {
			It("Should decode the body with the options", func() {
				var env imex.Envelope
				Expect(imex.Codec.Decode(
					[]byte(`{"version":1,"type":"log","name":"n","tag":"tag-7"}`),
					&env,
				)).To(Succeed())
				env = env.WithDecodeOptions(tagReader)
				Expect(env.Decode[tagged]()).To(Equal(tagged{Name: "n", Tag: 7}))
				Expect(env.DecodeOptions()).To(HaveLen(1))
			})

			It("Should keep replacing invalid UTF-8 in the body", func() {
				var env imex.Envelope
				Expect(imex.Codec.Decode(
					[]byte("{\"version\":1,\"tag\":\"tag-1\",\"x\":\"\xff\"}"),
					&env,
				)).To(Succeed())
				env = env.WithDecodeOptions(tagReader)
				p := MustSucceed(env.Decode[struct {
					Tag tag    `json:"tag"`
					X   string `json:"x"`
				}]())
				Expect(p.Tag).To(Equal(tag(1)))
				Expect(p.X).To(Equal("\uFFFD"))
			})
		})

		Describe("Decode", func() {
			It("Should decode the body into the requested type", func() {
				src := []byte(
					`{"version":1,"type":"log","name":"n","foo":42,"bar":"x"}`,
				)
				var env imex.Envelope
				Expect(json.Unmarshal(src, &env)).To(Succeed())
				p := MustSucceed(env.Decode[wirePayload]())
				Expect(p.Name).To(Equal("n"))
				Expect(p.Foo).To(Equal(42))
				Expect(p.Bar).To(Equal("x"))
			})

			It(
				"Should error cleanly when called on an envelope with no codec bound",
				func() {
					// Encode-side and hand-constructed envelopes have no codec bound;
					// Decode must return a descriptive error rather than panicking on a
					// nil-interface dispatch.
					env := imex.Envelope{Version: 1, Type: "log", Name: "n"}
					Expect(env.Decode[wirePayload]()).Error().
						To(MatchError(ContainSubstring("no codec bound")))
				},
			)

			It("Should fail on a type mismatch in the body", func() {
				src := []byte(
					`{"version":1,"type":"log","name":"n","foo":"not a number"}`,
				)
				var env imex.Envelope
				Expect(json.Unmarshal(src, &env)).To(Succeed())
				Expect(env.Decode[wirePayload]()).Error().To(
					MatchError(ContainSubstring("decode envelope body")),
				)
			})

			It("Should keep the cause of an error of a decode option", func() {
				var env imex.Envelope
				Expect(json.Unmarshal(
					[]byte(`{"version":1,"type":"log","name":"n"}`), &env,
				)).To(Succeed())
				cause := errors.New("the Core is closed")
				env = env.WithDecodeOptions(json.WithUnmarshalers(json.UnmarshalFunc(
					func([]byte, *string) error { return cause },
				)))
				Expect(env.Decode[wirePayload]()).Error().To(MatchError(cause))
			})
		})

		Describe("Encode", func() {
			It("Should stamp the headers and surface them on the envelope", func() {
				env := imex.Envelope{Version: 7, Type: "log"}
				Expect(env.Encode(wirePayload{Name: "n", Foo: 1})).To(Succeed())
				Expect(env.Version).To(Equal(imex.Version(7)))
				Expect(env.Type).To(Equal("log"))
				Expect(env.Name).To(Equal("n"))
			})

			It("Should accept a pre-reduced map body and merge it flat", func() {
				// A resource whose portable body is an opaque object (e.g. a task's
				// type-specific config) passes an already-reduced map instead of a
				// struct; the map's fields sit flat at the top level, not nested.
				env := imex.Envelope{Version: 3, Type: "task", Name: "n"}
				Expect(env.Encode(map[string]any{
					"sample_rate": 25,
					"channels":    []any{"a", "b"},
				})).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round["sample_rate"]).To(BeEquivalentTo(25))
				Expect(round["channels"]).To(Equal([]any{"a", "b"}))
				Expect(round["version"]).To(BeEquivalentTo(3))
				Expect(round["type"]).To(Equal("task"))
				Expect(round["name"]).To(Equal("n"))
			})

			It("Should let a map body's type and name override the headers", func() {
				env := imex.Envelope{Version: 1, Type: "env_type", Name: "env_name"}
				Expect(env.Encode(map[string]any{
					"type": "map_type",
					"name": "map_name",
				})).To(Succeed())
				Expect(env.Type).To(Equal("map_type"))
				Expect(env.Name).To(Equal("map_name"))
			})

			It("Should reduce a BodyExporter through its ExportBody", func() {
				env := imex.Envelope{Version: 2, Type: "arc"}
				Expect(env.Encode(bodyExported{Secret: "hidden"})).
					To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).ToNot(HaveKey("secret"))
				Expect(round["name"]).To(Equal("portable"))
				Expect(round["shape"]).To(Equal("portable"))
			})

			It("Should drop the key and the handle from the encoded body", func() {
				type keyed struct {
					Key    string `json:"key"`
					Handle string `json:"handle"`
					Name   string `json:"name"`
					Foo    int    `json:"foo"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(
					env.Encode(keyed{Key: "dropped", Handle: "n", Name: "n", Foo: 1}),
				).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).ToNot(HaveKey("key"))
				Expect(round).ToNot(HaveKey("handle"))
				Expect(round["name"]).To(Equal("n"))
				Expect(round["foo"]).To(BeEquivalentTo(1))
			})

			It("Should drop the reference fields it is given", func() {
				type referencing struct {
					Name   string   `json:"name"`
					Parent string   `json:"parent"`
					Labels []string `json:"labels"`
					Range  string   `json:"range"`
				}
				env := imex.Envelope{Version: 1, Type: "range"}
				Expect(env.Encode(
					referencing{
						Name:   "n",
						Parent: "p",
						Labels: []string{"l"},
						Range:  "r",
					},
					"parent",
					"labels",
				)).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).ToNot(HaveKey("parent"))
				Expect(round).ToNot(HaveKey("labels"))
				Expect(round["range"]).To(Equal("r"))
				Expect(round["name"]).To(Equal("n"))
			})

			Describe("Omit paths", func() {
				type leaf struct {
					Keep string `json:"keep"`
					Drop string `json:"drop"`
				}
				type payload struct {
					Name   string            `json:"name"`
					One    leaf              `json:"one"`
					List   []leaf            `json:"list"`
					Named  map[string]leaf   `json:"named"`
					Nested map[string][]leaf `json:"nested"`
					Mixed  []any             `json:"mixed"`
					Drop   string            `json:"drop"`
				}
				l := leaf{Keep: "k", Drop: "d"}
				DescribeTable("Should leave out what each path names",
					func(expected string, omit ...string) {
						env := imex.Envelope{Version: 1, Type: "log"}
						Expect(env.Encode(payload{
							Name:   "n",
							One:    l,
							List:   []leaf{l, l},
							Named:  map[string]leaf{"b": l, "a": l},
							Nested: map[string][]leaf{"a": {l}},
							Mixed:  []any{1, l, []any{}, map[string]any{}, nil},
							Drop:   "top",
						}, omit...)).To(Succeed())
						Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(
							`{"version":1,"type":"log","name":"n",` + expected + `}`,
						))
					},
					Entry("a field of a struct, and no field of its name elsewhere",
						`"one":{"keep":"k"},`+
							`"list":[{"keep":"k","drop":"d"},{"keep":"k","drop":"d"}],`+
							`"named":{"a":{"keep":"k","drop":"d"},`+
							`"b":{"keep":"k","drop":"d"}},`+
							`"nested":{"a":[{"keep":"k","drop":"d"}]},`+
							`"mixed":[1,{"keep":"k","drop":"d"},[],{},null],"drop":"top"`,
						"one.drop",
					),
					Entry("a field of each item, entry, and nested item",
						`"one":{"keep":"k","drop":"d"},`+
							`"list":[{"keep":"k"},{"keep":"k"}],`+
							`"named":{"a":{"keep":"k"},"b":{"keep":"k"}},`+
							`"nested":{"a":[{"keep":"k"}]},`+
							`"mixed":[1,{"keep":"k"},[],{},null]`,
						"list.*.drop", "named.*.drop", "nested.*.*.drop",
						"mixed.*.drop", "drop",
					),
					Entry("two fields of one struct, and whole fields",
						`"one":{},"mixed":[1,{"keep":"k","drop":"d"},[],{},null],`+
							`"drop":"top"`,
						"one.keep", "one.drop", "list", "named", "nested",
					),
					Entry("a path that matches no field",
						`"one":{"keep":"k","drop":"d"},"mixed":[1,`+
							`{"keep":"k","drop":"d"},[],{},null],"drop":"top"`,
						"list", "named", "nested", "one.absent", "drop.below", "gone",
					),
				)

				It("Should keep the escapes of the encoder", func() {
					env := imex.Envelope{Version: 1, Type: "log", Name: "n"}
					Expect(env.Encode(
						map[string]any{"a": map[string]any{"b": "<", "c": 1}}, "a.c",
					)).To(Succeed())
					Expect(string(MustSucceed(
						json.Marshal(env, jsontext.EscapeForHTML(false)),
					))).To(ContainSubstring(`"a":{"b":"<"}`))
					Expect(string(MustSucceed(
						json.Marshal(env, jsontext.EscapeForHTML(true)),
					))).To(ContainSubstring(`"a":{"b":"\u003c"}`))
				})
			})

			It("Should leave out an omitzero field that is absent", func() {
				type payload struct {
					Name  string `json:"name"`
					Group *int   `json:"group,omitzero"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(payload{Name: "n"})).To(Succeed())
				Expect(string(MustSucceed(json.Marshal(env)))).
					To(Equal(`{"version":1,"type":"log","name":"n"}`))
			})

			It("Should drop the reference fields of a map body", func() {
				env := imex.Envelope{Version: 1, Type: "task", Name: "n"}
				Expect(env.Encode(
					map[string]any{"rack": 1, "group": "consumers"}, "rack",
				)).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).ToNot(HaveKey("rack"))
				Expect(round["group"]).To(Equal("consumers"))
			})

			It(
				"Should fail when neither the envelope nor the data carries a type",
				func() {
					Expect(
						(&imex.Envelope{Version: 1}).Encode(
							wirePayload{Name: "n", Foo: 1},
						),
					).To(SatisfyAll(
						MatchError(ContainSubstring("type must be a non-empty string")),
						MatchError(ContainSubstring("validation error")),
					))
				},
			)

			It(
				"Should fall back to the data's json type field when the envelope type is empty",
				func() {
					type payload struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					env := imex.Envelope{Version: 1}
					Expect(env.Encode(payload{Name: "n", Type: "log"})).To(Succeed())
					Expect(env.Type).To(Equal("log"))
				},
			)

			It(
				"Should prefer the data's type and name over the envelope's when both are set",
				func() {
					type payload struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					env := imex.Envelope{Version: 1, Type: "env_type", Name: "env_name"}
					Expect(
						env.Encode(payload{Name: "data_name", Type: "data_type"}),
					).To(Succeed())
					Expect(env.Type).To(Equal("data_type"))
					Expect(env.Name).To(Equal("data_name"))
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round["type"]).To(Equal("data_type"))
					Expect(round["name"]).To(Equal("data_name"))
				},
			)

			It("Should fail when the data's type field is not a string", func() {
				type payload struct {
					Name string `json:"name"`
					Type int    `json:"type"`
				}
				Expect(
					(&imex.Envelope{Version: 1, Type: "log"}).Encode(
						payload{Name: "n", Type: 5},
					),
				).To(SatisfyAll(
					MatchError(ContainSubstring("type must be a string")),
					MatchError(ContainSubstring("validation error")),
				))
			})

			It("Should fail when the data is missing a top-level name field", func() {
				type missingName struct {
					Foo int `json:"foo"`
				}
				Expect(
					(&imex.Envelope{Version: 1, Type: "log"}).Encode(
						missingName{Foo: 1},
					),
				).To(MatchError(ContainSubstring("name")))
			})

			It("Should fail when the top-level name field is the wrong type", func() {
				type badName struct {
					Name int `json:"name"`
				}
				Expect(
					(&imex.Envelope{Version: 1, Type: "log"}).Encode(badName{Name: 5}),
				).To(MatchError(ContainSubstring("name")))
			})

			It("Should fail when the top-level name field is empty", func() {
				Expect(
					(&imex.Envelope{Version: 1, Type: "log"}).Encode(
						wirePayload{Name: "", Foo: 1},
					),
				).To(SatisfyAll(
					MatchError(ContainSubstring("name")),
					MatchError(ContainSubstring("validation error")),
				))
			})

			It("Should write a record with no name when the name is left out", func() {
				type payload struct {
					Keep string `json:"keep"`
				}
				env := imex.Envelope{Version: 1, Type: "retention_rule"}
				Expect(env.Encode(payload{Keep: "30d"}, "name")).To(Succeed())
				Expect(string(MustSucceed(json.Marshal(env)))).
					To(Equal(`{"version":1,"type":"retention_rule","keep":"30d"}`))
			})

			It(
				"Should leave the envelope untouched when the data's name field is empty",
				func() {
					type payload struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					env := imex.Envelope{Version: 1, Type: "env_type", Name: "env_name"}
					Expect(
						env.Encode(payload{Name: "", Type: "data_type"}),
					).To(MatchError(ContainSubstring("name must be a non-empty string")))
					Expect(env.Type).To(Equal("env_type"))
					Expect(env.Name).To(Equal("env_name"))
				},
			)

			It(
				"Should leave the envelope untouched when the data's type field is empty",
				func() {
					type payload struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					env := imex.Envelope{Version: 1, Type: "env_type", Name: "env_name"}
					Expect(
						env.Encode(payload{Name: "data_name", Type: ""}),
					).To(MatchError(ContainSubstring("type must be a non-empty string")))
					Expect(env.Type).To(Equal("env_type"))
					Expect(env.Name).To(Equal("env_name"))
				},
			)

			It(
				"Should fail when a field tagged json:\"-\" hides the name field",
				func() {
					type hidden struct {
						Name string `json:"-"`
						Foo  int    `json:"foo"`
					}
					Expect(
						(&imex.Envelope{Version: 1, Type: "log"}).Encode(
							hidden{Name: "n", Foo: 1},
						),
					).To(MatchError(ContainSubstring("name")))
				},
			)

			It(
				"Should key the wire body by the json tag, not the Go field name",
				func() {
					type payload struct {
						Name     string `json:"name"`
						FieldOne string `json:"field_one"`
					}
					env := imex.Envelope{Version: 1, Type: "log"}
					Expect(env.Encode(payload{Name: "n", FieldOne: "v"})).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKey("field_one"))
					Expect(round).NotTo(HaveKey("FieldOne"))
				},
			)

			It("Should strip comma options like omitempty from the json tag", func() {
				type payload struct {
					Name string `json:"name"`
					Foo  int    `json:"foo,omitempty"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(payload{Name: "n", Foo: 1})).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).To(HaveKey("foo"))
				Expect(round).NotTo(HaveKey("foo,omitempty"))
			})

			It("Should skip fields tagged json:\"-\" from the wire body", func() {
				type payload struct {
					Name   string `json:"name"`
					Hidden string `json:"-"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(payload{Name: "n", Hidden: "secret"})).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).NotTo(HaveKey("Hidden"))
				Expect(round).NotTo(HaveKey("-"))
			})

			It("Should skip exported fields that have no json tag", func() {
				type payload struct {
					Name     string `json:"name"`
					Untagged string
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(payload{Name: "n", Untagged: "v"})).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).NotTo(HaveKey("Untagged"))
			})

			It("Should skip fields whose json tag has an empty name", func() {
				// `json:",omitempty"` has no name component, and only an explicit tag
				// name keys a field.
				type payload struct {
					Name      string `json:"name"`
					EmptyName string `json:",omitempty"`
				}
				env := imex.Envelope{Version: 1, Type: "log"}
				Expect(env.Encode(payload{Name: "n", EmptyName: "v"})).To(Succeed())
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).NotTo(HaveKey("EmptyName"))
			})

			It("Should reject a pointer to the resource", func() {
				Expect(
					(&imex.Envelope{Version: 1, Type: "log"}).Encode(
						&wirePayload{Name: "n", Foo: 1},
					),
				).To(MatchError(ContainSubstring("expected struct")))
			})

			It(
				"Should preserve nested struct, slice, and map fields on the wire",
				func() {
					type inner struct {
						A int `json:"a"`
					}
					type payload struct {
						Name     string            `json:"name"`
						Inner    inner             `json:"inner"`
						Channels []int             `json:"channels"`
						Labels   map[string]string `json:"labels"`
					}
					env := imex.Envelope{Version: 1, Type: "log"}
					Expect(env.Encode(payload{
						Name:     "n",
						Inner:    inner{A: 1},
						Channels: []int{1, 2, 3},
						Labels:   map[string]string{"k": "v"},
					})).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(
						round["inner"],
					).To(HaveKeyWithValue("a", BeNumerically("==", 1)))
					Expect(round["channels"]).To(HaveLen(3))
					Expect(round["labels"]).To(HaveKeyWithValue("k", "v"))
				},
			)

			It(
				"Should promote the fields of an embedded struct to the top level",
				func() {
					type base struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					type payload struct {
						base
						Foo int `json:"foo"`
					}
					env := imex.Envelope{Version: 1}
					Expect(
						env.Encode(payload{Name: "n", Type: "log", Foo: 1}),
					).To(Succeed())
					Expect(env.Type).To(Equal("log"))
					Expect(env.Name).To(Equal("n"))
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKeyWithValue("name", "n"))
					Expect(round).To(HaveKeyWithValue("type", "log"))
					Expect(round).To(HaveKeyWithValue("foo", BeNumerically("==", 1)))
					Expect(round).NotTo(HaveKey("base"))
				},
			)

			It(
				"Should promote the fields of a non-nil embedded pointer to a struct",
				func() {
					type Base struct {
						Name string `json:"name"`
						Type string `json:"type"`
					}
					type payload struct {
						*Base
						Foo int `json:"foo"`
					}
					env := imex.Envelope{Version: 1}
					Expect(
						env.Encode(
							payload{Base: &Base{Name: "n", Type: "log"}, Foo: 1},
						),
					).To(Succeed())
					Expect(env.Type).To(Equal("log"))
					Expect(env.Name).To(Equal("n"))
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKeyWithValue("name", "n"))
					Expect(round).To(HaveKeyWithValue("type", "log"))
					Expect(round).To(HaveKeyWithValue("foo", BeNumerically("==", 1)))
				},
			)

			It("Should skip a nil embedded pointer without panicking", func() {
				type Base struct {
					Extra string `json:"extra"`
				}
				type payload struct {
					*Base
					Name string `json:"name"`
					Type string `json:"type"`
				}
				env := imex.Envelope{Version: 1}
				Expect(
					env.Encode(payload{Base: nil, Name: "n", Type: "log"}),
				).To(Succeed())
				Expect(env.Type).To(Equal("log"))
				Expect(env.Name).To(Equal("n"))
				b := MustSucceed(json.Marshal(env))
				var round map[string]any
				Expect(json.Unmarshal(b, &round)).To(Succeed())
				Expect(round).To(HaveKeyWithValue("name", "n"))
				Expect(round).NotTo(HaveKey("extra"))
			})

			It(
				"Should promote fields through a nested chain of embedded structs",
				func() {
					type deep struct {
						Name string `json:"name"`
					}
					type mid struct {
						deep
						Type string `json:"type"`
					}
					type payload struct {
						mid
						Foo int `json:"foo"`
					}
					env := imex.Envelope{Version: 1}
					Expect(
						env.Encode(payload{Name: "n", Type: "log", Foo: 1}),
					).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKeyWithValue("name", "n"))
					Expect(round).To(HaveKeyWithValue("type", "log"))
					Expect(round).To(HaveKeyWithValue("foo", BeNumerically("==", 1)))
				},
			)

			It(
				"Should let a shallower field override a promoted embedded field of the same name",
				func() {
					type base struct {
						Name string `json:"name"`
					}
					type payload struct {
						base
						Name string `json:"name"`
					}
					env := imex.Envelope{Version: 1, Type: "log"}
					Expect(
						env.Encode(
							payload{base: base{Name: "embedded"}, Name: "outer"},
						),
					).To(Succeed())
					Expect(env.Name).To(Equal("outer"))
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKeyWithValue("name", "outer"))
				},
			)

			It(
				"Should nest, not promote, an embedded struct that carries its own json tag",
				func() {
					type Wrapped struct {
						Inner string `json:"inner"`
					}
					type payload struct {
						Wrapped `json:"wrapped"`

						Name string `json:"name"`
					}
					env := imex.Envelope{Version: 1, Type: "log"}
					Expect(env.Encode(payload{Inner: "v", Name: "n"})).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var round map[string]any
					Expect(json.Unmarshal(b, &round)).To(Succeed())
					Expect(round).To(HaveKey("wrapped"))
					Expect(round["wrapped"]).To(HaveKeyWithValue("inner", "v"))
					Expect(round).NotTo(HaveKey("inner"))
				},
			)
		})

		Describe("Round-trip", func() {
			It(
				"Should preserve nested content across Encode → Marshal → Unmarshal → Decode",
				func() {
					type payload struct {
						Name          string  `json:"name"`
						Channels      []int64 `json:"channels"`
						RemoteCreated bool    `json:"remote_created"`
					}
					src := payload{
						Name:          "n",
						Channels:      []int64{1, 2, 3},
						RemoteCreated: true,
					}
					env := imex.Envelope{Version: 7, Type: "log"}
					Expect(env.Encode(src)).To(Succeed())
					b := MustSucceed(json.Marshal(env))
					var roundEnv imex.Envelope
					Expect(json.Unmarshal(b, &roundEnv)).To(Succeed())
					Expect(roundEnv.Version).To(Equal(imex.Version(7)))
					Expect(roundEnv.Type).To(Equal("log"))
					Expect(roundEnv.Name).To(Equal("n"))
					Expect(roundEnv.Decode[payload]()).To(Equal(src))
				},
			)
		})
	})

	Describe("NewErrUnsupportedVersion", func() {
		It(
			"Should produce a message naming the resource type, given, and supported versions",
			func() {
				Expect(imex.NewErrUnsupportedVersion("log", 5, 1)).To(And(
					MatchError(
						ContainSubstring(`this Core supports "log" up to version`),
					),
					MatchError(ContainSubstring("the file has version 5")),
					MatchError(ContainSubstring("up to version 1,")),
				))
			},
		)

		It("Should name an older version that no export wrote", func() {
			Expect(imex.NewErrUnsupportedVersion("color", 0, 1)).To(MatchError(
				ContainSubstring(
					`no export wrote "color" at version 0, which the file has`,
				),
			))
		})

		It("Should mention validation in the error message", func() {
			Expect(imex.NewErrUnsupportedVersion("log", 5, 1)).
				To(MatchError(ContainSubstring("validation")))
		})

		It("Should be path-scoped to the version field", func() {
			Expect(imex.NewErrUnsupportedVersion("log", 5, 1)).
				To(MatchError(ContainSubstring("version")))
		})

		It("Should reflect the resource type passed in", func() {
			Expect(imex.NewErrUnsupportedVersion("schematic", 99, 4)).
				To(And(
					MatchError(ContainSubstring(
						`this Core supports "schematic" up to version 4, ` +
							"and the file has version 99",
					)),
				))
		})
	})

	Describe("Version", func() {
		DescribeTable("Should decode the numeric and legacy semver forms",
			func(raw string, expected imex.Version) {
				var v imex.Version
				Expect(json.Unmarshal([]byte(raw), &v)).To(Succeed())
				Expect(v).To(Equal(expected))
			},
			Entry("numeric", "2", imex.Version(2)),
			Entry("legacy v0 semver", `"0.0.0"`, imex.Version(0)),
			Entry("legacy v1 semver", `"1.0.0"`, imex.Version(1)),
			Entry("legacy high major", `"42.0.0"`, imex.Version(42)),
		)

		DescribeTable("Should reject an unparsable version",
			func(raw string) {
				var v imex.Version
				Expect(json.Unmarshal([]byte(raw), &v)).
					To(MatchError(ContainSubstring("version")))
			},
			Entry("non-zero minor/patch", `"1.2.3"`),
			Entry("not a semver", `"garbage"`),
			Entry("wrong type", "true"),
			Entry("fractional number", "1.5"),
			Entry("negative number", "-1"),
			Entry("composite value", "[1]"),
			Entry("null", "null"),
		)
	})
})
