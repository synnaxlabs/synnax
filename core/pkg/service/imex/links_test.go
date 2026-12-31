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
	"encoding/json/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// part is an item of a linked record.
type part struct {
	Key   string `json:"key"`
	Color string `json:"color,omitempty"`
	Note  string `json:"note,omitempty"`
}

// linked is a record whose file names colors and labels.
type linked struct {
	Name   string          `json:"name"`
	Color  string          `json:"color,omitempty"`
	Labels []string        `json:"labels,omitempty"`
	Parts  []part          `json:"parts"`
	Named  map[string]part `json:"named,omitempty"`
	Owner  string          `json:"owner,omitempty"`
}

var links = []imex.Link{
	{Path: "color", Type: resource.TypeColor},
	{Path: "labels.*", Type: resource.TypeLabel},
	{Path: "parts.*.color", Type: resource.TypeColor},
	{Path: "named.*.color", Type: resource.TypeColor},
}

// drawn are the links of a record whose parts each draw a symbol: one that a user made,
// or one that the Core does not have.
var drawn = []imex.Link{{
	Path:     "parts.*.symbol.key",
	Type:     resource.TypeSchematicSymbol,
	Union:    "parts.*.symbol.type",
	Variants: []string{"custom"},
}}

// tabs are the links of a record whose panes hold tabs or two more panes. A tab is
// nothing without the record that it shows.
var tabs = []imex.Link{{
	Path:     "root.**.tabs.*.record",
	ID:       true,
	Item:     true,
	Union:    "root.**.tabs.*.shows",
	Variants: []string{"record"},
}}

var _ = Describe("Links", func() {
	encoded := func(v linked, omit ...string) imex.Envelope {
		GinkgoHelper()
		env := imex.Envelope{Version: testVersion, Type: "linked", Name: v.Name}
		Expect(env.Encode(v, omit...)).To(Succeed())
		return env
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	full := linked{
		Name:   "Feed",
		Color:  "red",
		Labels: []string{"a", "b"},
		Parts:  []part{{Key: "p1", Color: "blue"}, {Key: "p2"}},
		Named:  map[string]part{"left": {Key: "p3", Color: "green"}},
	}

	Describe("MapLinks", func() {
		upper := func(
			_ imex.Link, _ []string, from imex.Name,
		) (imex.Name, bool, error) {
			return imex.Name{Text: strings.ToUpper(from.Text)}, true, nil
		}
		want := linked{
			Name:   "Feed",
			Color:  "RED",
			Labels: []string{"A", "B"},
			Parts:  []part{{Key: "p1", Color: "BLUE"}, {Key: "p2"}},
			Named:  map[string]part{"left": {Key: "p3", Color: "GREEN"}},
		}

		It("Should replace the text of each link of a file", func() {
			env := encoded(full)
			file := read(string(MustSucceed(json.Marshal(env))))
			got := MustSucceed(file.MapLinks(links, upper))
			Expect(MustSucceed(got.Decode[linked]())).To(Equal(want))
			Expect(MustSucceed(file.Decode[linked]())).To(Equal(full))
		})

		It("Should replace the text of each link of a frozen envelope", func() {
			env := encoded(full)
			frozen := MustSucceed(env.Freeze())
			got := MustSucceed(frozen.MapLinks(links, upper))
			wanted := encoded(want)
			Expect(MustSucceed(json.Marshal(got))).
				To(MatchJSON(MustSucceed(json.Marshal(wanted))))
		})

		It("Should give the type and the path of each link", func() {
			env := encoded(full)
			file := read(string(MustSucceed(json.Marshal(env))))
			found := make(map[string]resource.Type)
			MustSucceed(file.MapLinks(links, func(
				l imex.Link, at []string, from imex.Name,
			) (imex.Name, bool, error) {
				found[strings.Join(at, ".")] = l.Type
				return from, true, nil
			}))
			Expect(found).To(Equal(map[string]resource.Type{
				"color":            resource.TypeColor,
				"labels.0":         resource.TypeLabel,
				"labels.1":         resource.TypeLabel,
				"parts.0.color":    resource.TypeColor,
				"named.left.color": resource.TypeColor,
			}))
		})

		It("Should leave out each link that change does not keep", func() {
			env := encoded(full)
			file := read(string(MustSucceed(json.Marshal(env))))
			got := MustSucceed(file.MapLinks(links, func(
				_ imex.Link, _ []string, from imex.Name,
			) (imex.Name, bool, error) {
				return from, from.Text != "red" && from.Text != "a", nil
			}))
			kept := full
			kept.Color, kept.Labels = "", []string{"b"}
			Expect(MustSucceed(got.Decode[linked]())).To(Equal(kept))
		})

		It("Should replace a link only in a variant that holds it", func() {
			file := read(`{"version":1,"type":"drawn","name":"Feed","parts":[
				{"key":"p1","symbol":{"type":"custom","key":"valve"}},
				{"key":"p2","symbol":{"key":"valve","type":"missing"}},
				{"key":"p3","symbol":{"key":"valve"}}
			]}`)
			got := MustSucceed(file.MapLinks(drawn, upper))
			Expect(MustSucceed(got.Decode[map[string]any]())["parts"]).To(Equal([]any{
				map[string]any{"key": "p1", "symbol": map[string]any{
					"type": "custom", "key": "VALVE",
				}},
				map[string]any{"key": "p2", "symbol": map[string]any{
					"type": "missing", "key": "valve",
				}},
				map[string]any{"key": "p3", "symbol": map[string]any{
					"key": "valve",
				}},
			}))
		})

		It("Should leave a field that holds no text as it is", func() {
			file := read(`{"version":1,"type":"linked","name":"Feed","color":7}`)
			got := MustSucceed(file.MapLinks(links, upper))
			Expect(MustSucceed(got.Decode[map[string]any]())).
				To(HaveKeyWithValue("color", BeEquivalentTo(7)))
		})

		It("Should replace invalid UTF-8, as the read of a file does", func() {
			var file imex.Envelope
			Expect(imex.Codec.Decode([]byte("{\"version\":1,\"type\":\"linked\","+
				"\"name\":\"Feed\",\"color\":\"red\",\"owner\":\"\xff\"}"), &file)).
				To(Succeed())
			got := MustSucceed(file.MapLinks(links, upper))
			Expect(MustSucceed(got.Decode[linked]())).To(Equal(linked{
				Name: "Feed", Color: "RED", Owner: "\uFFFD",
			}))
		})

		It("Should return the error of change", func() {
			env := encoded(full)
			file := read(string(MustSucceed(json.Marshal(env))))
			errGone := errors.New("no such color")
			Expect(file.MapLinks(links, func(
				imex.Link, []string, imex.Name,
			) (imex.Name, bool, error) {
				return imex.Name{}, false, errGone
			})).Error().To(MatchError(errGone))
		})

		Describe("a field that holds a resource ID", func() {
			ids := []imex.Link{{Path: "objects.*", ID: true}}
			objects := func(list string) imex.Envelope {
				GinkgoHelper()
				return read(`{"version":1,"type":"linked","name":"Feed","objects":` +
					list + `}`)
			}

			It("Should give the type of the record and replace its name", func() {
				file := objects(`[{"type":"log","key":"k1"},{"type":"label","key":""}]`)
				found := make(map[string]imex.Name)
				got := MustSucceed(file.MapLinks(ids, func(
					l imex.Link, at []string, from imex.Name,
				) (imex.Name, bool, error) {
					found[strings.Join(at, ".")+" "+string(l.Type)] = from
					if from.Text == "" {
						return from, true, nil
					}
					return imex.Name{Text: "Feed.Main", Project: "Fridge"}, true, nil
				}))
				Expect(found).To(Equal(map[string]imex.Name{
					"objects.0 log":   {Text: "k1"},
					"objects.1 label": {},
				}))
				Expect(MustSucceed(got.Decode[map[string]any]())["objects"]).
					To(Equal([]any{
						map[string]any{
							"type": "log", "project": "Fridge", "key": "Feed.Main",
						},
						map[string]any{"type": "label", "key": ""},
					}))
			})

			It("Should read the project of a name", func() {
				file := objects(
					`[{"type":"log","project":"Fridge","key":"Feed.Main"}]`,
				)
				got := MustSucceed(file.MapLinks(ids, func(
					_ imex.Link, _ []string, from imex.Name,
				) (imex.Name, bool, error) {
					Expect(from).To(Equal(
						imex.Name{Text: "Feed.Main", Project: "Fridge"},
					))
					return imex.Name{Text: "k1"}, true, nil
				}))
				Expect(MustSucceed(got.Decode[map[string]any]())["objects"]).
					To(Equal([]any{map[string]any{"type": "log", "key": "k1"}}))
			})

			It("Should leave out each ID that change does not keep", func() {
				file := objects(`[{"type":"log","key":"k1"},{"type":"log","key":"k2"}]`)
				got := MustSucceed(file.MapLinks(ids, func(
					_ imex.Link, _ []string, from imex.Name,
				) (imex.Name, bool, error) {
					return from, from.Text != "k1", nil
				}))
				Expect(MustSucceed(got.Decode[map[string]any]())["objects"]).
					To(Equal([]any{map[string]any{"type": "log", "key": "k2"}}))
			})

			DescribeTable(
				"Should refuse an ID that could name every record",
				func(id, path string) {
					file := objects(`[` + id + `]`)
					Expect(file.MapLinks(ids, upper)).Error().To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(path)),
					))
				},
				Entry("with no key", `{"type":"log"}`, "objects.0.key"),
				Entry("with a field of another name",
					`{"type":"log","key":"","name":"Main"}`, "objects.0"),
				Entry(
					"with a number as its key",
					`{"type":"log","key":7}`,
					"objects.0",
				),
			)
		})
	})

	Describe("WithField", func() {
		It("Should put the field after the headers", func() {
			env := encoded(full)
			frozen := MustSucceed(env.Freeze())
			got := MustSucceed(frozen.WithField("builtin", "Open"))
			Expect(string(MustSucceed(json.Marshal(got)))).To(HavePrefix(
				`{"version":1,"type":"linked","name":"Feed","builtin":"Open",` +
					`"color":"red",`,
			))
		})

		It("Should replace the field of a frozen envelope", func() {
			env := encoded(full)
			frozen := MustSucceed(env.Freeze())
			got := MustSucceed(frozen.WithField("color", "white"))
			file := read(string(MustSucceed(json.Marshal(got))))
			Expect(MustBeOK(file.Field("color"))).To(Equal("white"))
		})
	})

	Describe("WithoutFields", func() {
		It("Should leave out each named field and no other", func() {
			file := read(`{"version":1,"type":"linked","name":"Feed","color":"red",
				"owner":"core"}`)
			got := MustSucceed(file.WithoutFields("color", "labels"))
			Expect(MustSucceed(got.Decode[linked]())).
				To(Equal(linked{Name: "Feed", Owner: "core"}))
			Expect(MustSucceed(file.Decode[linked]()).Color).To(Equal("red"))
		})
	})

	Describe("WithoutNewKeys", func() {
		const (
			old  = "11111111-1111-4111-8111-111111111111"
			made = "22222222-2222-4222-8222-222222222222"
			used = "33333333-3333-4333-8333-333333333333"
			none = "00000000-0000-0000-0000-000000000000"
		)
		It("Should leave out each key that only the new text holds, once", func() {
			env := encoded(linked{
				Name:  "Feed",
				Color: used,
				Parts: []part{
					{Key: old},
					{Key: made},
					{Key: used},
					{Key: "p1"},
					{Key: none},
					{Key: none},
					{Note: "no key"},
				},
				Named: map[string]part{"left": {Key: made[:35] + "3"}},
			})
			frozen := MustSucceed(env.Freeze())
			got := MustSucceed(
				frozen.WithoutNewKeys(`{"parts":[{"key":"`+old+`"}]}`, links),
			)
			Expect(string(MustSucceed(json.Marshal(got)))).To(SatisfyAll(
				ContainSubstring(`"key":"`+old+`"`),
				ContainSubstring(`"key":"`+used+`"`),
				ContainSubstring(`"key":"p1"`),
				Not(ContainSubstring(made[:35])),
				Not(ContainSubstring(none)),
				Not(ContainSubstring(`"key":""`)),
			))
			Expect(string(MustSucceed(json.Marshal(frozen)))).
				To(ContainSubstring(made))
		})

		It("Should keep the key of a link", func() {
			env := encoded(linked{Name: "Feed", Parts: []part{{}, {Key: made}}})
			frozen := MustSucceed(env.Freeze())
			got := MustSucceed(frozen.WithoutNewKeys("", []imex.Link{
				{Path: "parts.*", ID: true},
			}))
			Expect(string(MustSucceed(json.Marshal(got)))).
				To(ContainSubstring(`"parts":[{"key":""},{"key":"` + made + `"}]`))
		})
	})

	Describe("Field", func() {
		It("Should return the text of a field, and false for any other", func() {
			file := read(`{"version":1,"type":"linked","name":"Feed","color":"red",
				"parts":[]}`)
			Expect(MustBeOK(file.Field("color"))).To(Equal("red"))
			for _, name := range []string{"parts", "owner"} {
				_, ok := file.Field(name)
				Expect(ok).To(BeFalse())
			}
		})
	})

	Describe("Keep", func() {
		none := func(imex.Link, string) (bool, error) { return false, nil }
		stored := linked{
			Name:  "Feed",
			Color: "red",
			Parts: []part{
				{Key: "p1", Color: "blue", Note: "one"},
				{Key: "p2", Color: "green", Note: "two"},
			},
			Owner: "core",
		}
		keep := func(
			text string,
			unnamed func(imex.Link, string) (bool, error),
		) linked {
			GinkgoHelper()
			file := read(text)
			got := MustSucceed(
				file.Keep(encoded(stored, "owner", "parts.*.note"), links, unnamed),
			)
			return MustSucceed(got.Decode[linked]())
		}

		It("Should take each omitted field from the record", func() {
			Expect(keep(`{"version":1,"type":"linked","name":"Feed","parts":[
				{"key":"p2"},{"key":"p1","color":"blue"}
			]}`, none)).To(Equal(linked{
				Name: "Feed",
				Parts: []part{
					{Key: "p2", Note: "two"},
					{Key: "p1", Color: "blue", Note: "one"},
				},
				Owner: "core",
			}))
		})

		It("Should replace an omitted field that the file holds", func() {
			got := keep(`{"version":1,"type":"linked","name":"Feed","owner":"file",
				"parts":[{"key":"p1","note":"file"}]}`, none)
			Expect(got.Owner).To(Equal("core"))
			Expect(got.Parts).To(Equal([]part{{Key: "p1", Note: "one"}}))
		})

		It("Should give nothing to a part that the record does not hold", func() {
			got := keep(`{"version":1,"type":"linked","name":"Feed",
				"parts":[{"key":"p9","note":"file"}]}`, none)
			Expect(got.Parts).To(HaveLen(1))
			Expect(got.Parts[0].Key).To(Equal("p9"))
			Expect(got.Parts[0].Color).To(BeEmpty())
		})

		It("Should keep an unnamed link only where the file holds none", func() {
			got := keep(`{"version":1,"type":"linked","name":"Feed","color":"white",
				"parts":[{"key":"p1"},{"key":"p2"}]}`,
				func(l imex.Link, text string) (bool, error) {
					Expect(l.Type).To(Equal(resource.TypeColor))
					return text != "green", nil
				},
			)
			Expect(got.Color).To(Equal("white"))
			Expect(got.Parts).To(Equal([]part{
				{Key: "p1", Color: "blue", Note: "one"}, {Key: "p2", Note: "two"},
			}))
		})

		It(
			"Should keep the unnamed links of a list that the file does not hold",
			func() {
				file := read(`{"version":1,"type":"linked","name":"Feed","parts":[]}`)
				got := MustSucceed(file.Keep(
					encoded(linked{Name: "Feed", Labels: []string{"a", "b"}}),
					links,
					func(_ imex.Link, text string) (bool, error) {
						return text == "b", nil
					},
				))
				Expect(
					MustSucceed(got.Decode[linked]()).Labels,
				).To(Equal([]string{"b"}))
			},
		)

		It("Should leave out an object that the file does not hold", func() {
			file := read(`{"version":1,"type":"linked","name":"Feed","parts":[]}`)
			got := MustSucceed(file.Keep(
				encoded(linked{
					Name:  "Feed",
					Parts: []part{{Key: "p1", Color: "red"}},
					Named: map[string]part{"left": {Key: "p2", Color: "blue"}},
				}),
				links,
				func(imex.Link, string) (bool, error) { return true, nil },
			))
			Expect(MustSucceed(got.Decode[linked]())).
				To(Equal(linked{Name: "Feed", Parts: []part{}}))
		})

		It("Should match the items of a list with no key by their channel", func() {
			held := imex.Envelope{Version: testVersion, Type: "listed", Name: "Feed"}
			Expect(held.Encode(map[string]any{"channels": []any{
				map[string]any{"channel": "pt_01", "color": "red"},
				map[string]any{"channel": "pt_02", "color": "blue"},
			}})).To(Succeed())
			file := read(`{"version":1,"type":"listed","name":"Feed","channels":[
				{"channel":"pt_02","alias":"Tank"},{"channel":"pt_03"},{"channel":"pt_01"}
			]}`)
			got := MustSucceed(file.Keep(
				held,
				[]imex.Link{{Path: "channels.*.color", Type: resource.TypeColor}},
				func(imex.Link, string) (bool, error) { return true, nil },
			))
			Expect(MustSucceed(got.Decode[map[string]any]())["channels"]).
				To(Equal([]any{
					map[string]any{
						"channel": "pt_02",
						"alias":   "Tank",
						"color":   "blue",
					},
					map[string]any{"channel": "pt_03"},
					map[string]any{"channel": "pt_01", "color": "red"},
				}))
		})

		It("Should match a line with no key by its axis and its channel", func() {
			line := func(key, axis, color string) map[string]any {
				return map[string]any{
					"key": key, "y_axis": axis, "y_channel": "pt_01", "color": color,
				}
			}
			held := imex.Envelope{Version: testVersion, Type: "drawn", Name: "Feed"}
			Expect(held.Encode(
				map[string]any{"lines": []any{
					line("l1", "y1", "red"), line("l2", "y2", "blue"),
				}},
				"lines.*.key",
			)).To(Succeed())
			file := read(`{"version":1,"type":"drawn","name":"Feed","lines":[
				{"y_axis":"y2","y_channel":"pt_01"},
				{"y_axis":"y1","y_channel":"pt_02"},
				{"y_axis":"y1","y_channel":"pt_01"}
			]}`)
			got := MustSucceed(file.Keep(
				held,
				[]imex.Link{{Path: "lines.*.color", Type: resource.TypeColor}},
				func(imex.Link, string) (bool, error) { return true, nil },
			))
			Expect(MustSucceed(got.Decode[map[string]any]())["lines"]).
				To(Equal([]any{
					line("l2", "y2", "blue"),
					map[string]any{"y_axis": "y1", "y_channel": "pt_02"},
					line("l1", "y1", "red"),
				}))
		})

		DescribeTable("Should keep an unnamed link only in the same variant",
			func(symbol string, want map[string]any) {
				held := imex.Envelope{Version: testVersion, Type: "drawn", Name: "Feed"}
				Expect(held.Encode(map[string]any{"parts": []any{map[string]any{
					"key":    "p1",
					"symbol": map[string]any{"type": "custom", "key": "valve"},
				}}})).To(Succeed())
				file := read(`{"version":1,"type":"drawn","name":"Feed","parts":[
					{"key":"p1","symbol":` + symbol + `}
				]}`)
				got := MustSucceed(file.Keep(held, drawn, func(
					imex.Link, string,
				) (bool, error) {
					return true, nil
				}))
				Expect(MustSucceed(got.Decode[map[string]any]())["parts"]).
					To(Equal([]any{map[string]any{"key": "p1", "symbol": want}}))
			},
			Entry("which the file still holds", `{"type":"custom"}`,
				map[string]any{"type": "custom", "key": "valve"}),
			Entry("which the file replaces", `{"type":"builtin","name":"pump"}`,
				map[string]any{"type": "builtin", "name": "pump"}),
		)

		It("Should keep an unnamed resource ID, and no ID with an empty key", func() {
			held := imex.Envelope{Version: testVersion, Type: "listed", Name: "Feed"}
			Expect(held.Encode(map[string]any{"objects": []any{
				map[string]any{"type": "log", "key": "k1"},
				map[string]any{"type": "log", "key": ""},
				map[string]any{"type": "log", "key": "k2"},
			}})).To(Succeed())
			file := read(`{"version":1,"type":"listed","name":"Feed","objects":[
				{"type":"log","key":"k2"}
			]}`)
			got := MustSucceed(file.Keep(
				held,
				[]imex.Link{{Path: "objects.*", ID: true}},
				func(l imex.Link, key string) (bool, error) {
					Expect(l.Type).To(Equal(resource.Type("log")))
					Expect(key).ToNot(BeEmpty())
					return key == "k1", nil
				},
			))
			Expect(MustSucceed(got.Decode[map[string]any]())["objects"]).
				To(ConsistOf(
					map[string]any{"type": "log", "key": "k1"},
					map[string]any{"type": "log", "key": "k2"},
				))
		})

		It("Should return the error of unnamed", func() {
			file := read(`{"version":1,"type":"linked","name":"Feed","parts":[]}`)
			errRead := errors.New("read failed")
			Expect(file.Keep(encoded(stored), links, func(
				imex.Link, string,
			) (bool, error) {
				return false, errRead
			})).Error().To(MatchError(errRead))
		})
	})

	Describe("a structure that holds itself", func() {
		tab := func(key, id string) string {
			return `{"key":"` + key + `","shows":"record",` +
				`"record":{"type":"log","key":"` + id + `"}}`
		}
		const docs = `{"key":"docs","shows":"docs","record":"none"}`
		pane := func(tabs ...string) string {
			return `{"tabs":[` + strings.Join(tabs, ",") + `]}`
		}
		split := func(first, last string) string {
			return `{"first":` + first + `,"last":` + last + `}`
		}
		file := func(root string) string {
			return `{"version":1,"type":"linked","name":"Feed","root":` + root + `}`
		}
		// keepAll puts back what the file text leaves out of the record stored. No
		// path names a record whose key starts with "x".
		keepAll := func(text, stored string) string {
			GinkgoHelper()
			var body map[string]any
			Expect(json.Unmarshal([]byte(stored), &body)).To(Succeed())
			held := imex.Envelope{Version: testVersion, Type: "linked", Name: "Feed"}
			Expect(held.Encode(map[string]any{"root": body["root"]})).To(Succeed())
			env := read(text)
			got := MustSucceed(env.Keep(held, tabs, func(
				_ imex.Link, key string,
			) (bool, error) {
				return strings.HasPrefix(key, "x"), nil
			}))
			return string(MustSucceed(json.Marshal(
				MustSucceed(got.Decode[map[string]any]()),
			)))
		}

		It("Should find each link at any depth", func() {
			env := read(file(split(
				pane(tab("a", "k1")), split(pane(tab("b", "k2"), docs), pane()),
			)))
			found := make(map[string]string)
			got := MustSucceed(env.MapLinks(tabs, func(
				_ imex.Link, at []string, from imex.Name,
			) (imex.Name, bool, error) {
				found[strings.Join(at, ".")] = from.Text
				return imex.Name{Text: strings.ToUpper(from.Text)}, true, nil
			}))
			Expect(found).To(Equal(map[string]string{
				"root.first.tabs.0.record":      "k1",
				"root.last.first.tabs.0.record": "k2",
			}))
			Expect(string(MustSucceed(json.Marshal(
				MustSucceed(got.Decode[map[string]any]()),
			)))).To(MatchJSON(file(split(
				pane(tab("a", "K1")), split(pane(tab("b", "K2"), docs), pane()),
			))))
		})

		It("Should leave out the whole item of a link that no name fits", func() {
			env := read(file(split(
				pane(tab("a", "k1"), tab("b", "k2")), pane(tab("c", "k1")),
			)))
			got := MustSucceed(env.MapLinks(tabs, func(
				_ imex.Link, _ []string, from imex.Name,
			) (imex.Name, bool, error) {
				return from, from.Text != "k1", nil
			}))
			Expect(string(MustSucceed(json.Marshal(
				MustSucceed(got.Decode[map[string]any]()),
			)))).To(MatchJSON(file(split(pane(tab("b", "k2")), pane()))))
		})

		DescribeTable("Keep", func(text, stored, want string) {
			Expect(keepAll(file(text), file(stored))).To(MatchJSON(file(want)))
		},
			Entry("Should put each unnamed item back in its place",
				split(pane(tab("b", "k1"), docs), pane()),
				split(pane(tab("a", "x1"), tab("b", "k1"), tab("c", "x2"), docs),
					pane(tab("d", "x3"))),
				split(pane(tab("a", "x1"), tab("b", "k1"), tab("c", "x2"), docs),
					pane(tab("d", "x3"))),
			),
			Entry("Should leave out a named item that the file does not hold",
				pane(docs),
				pane(tab("a", "k1"), tab("b", "x1"), docs),
				pane(tab("b", "x1"), docs),
			),
			Entry("Should leave out an item with no link that the file does not hold",
				pane(tab("a", "k1")),
				pane(docs, tab("a", "k1")),
				pane(tab("a", "k1")),
			),
			Entry("Should take the record of an item from the file",
				pane(tab("a", "k1")),
				pane(tab("a", "x1")),
				pane(tab("a", "k1")),
			),
			Entry("Should give nothing to an item that shows something else now",
				pane(`{"key":"a","shows":"docs"}`),
				pane(tab("a", "x1")),
				pane(`{"key":"a","shows":"docs"}`),
			),
			Entry("Should leave out the items of a pane that the file does not hold",
				pane(tab("b", "k1")),
				split(pane(tab("a", "x1")), pane(tab("b", "k1"))),
				pane(tab("b", "k1")),
			),
		)
	})
})
