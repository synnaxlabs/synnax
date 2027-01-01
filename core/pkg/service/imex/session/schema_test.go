// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"path"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/defaults"
	schemas "github.com/synnaxlabs/x/jsonschema"
	. "github.com/synnaxlabs/x/testutil"
)

// formatImporter is an Importer that only gives its format.
type formatImporter struct {
	imex.Importer
	format imex.Format
}

func (i formatImporter) Format(string) imex.Format { return i.format }

var _ = Describe("Schema", Ordered, func() {
	var (
		c      core
		schema *jsonschema.Schema
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		c = openCore(ctx)
		text := MustSucceed(json.Marshal(MustSucceed(session.Schema(c.ImEx))))
		compiler := jsonschema.NewCompiler()
		Expect(compiler.AddResource("tree.json", MustSucceed(
			jsonschema.UnmarshalJSON(strings.NewReader(string(text))),
		))).To(Succeed())
		schema = MustSucceed(compiler.Compile("tree.json"))
	})
	// check returns what the schema finds wrong in text, the content of a file.
	check := func(text string) error {
		GinkgoHelper()
		return schema.Validate(MustSucceed(
			jsonschema.UnmarshalJSON(strings.NewReader(text)),
		))
	}
	// record returns the file of a record of today of the file type typ, with fields.
	record := func(typ, fields string) string {
		GinkgoHelper()
		version := strconv.Itoa(int(c.ImEx.Formats()[typ].Version))
		if fields != "" {
			fields = "," + fields
		}
		return `{"version":` + version + `,"type":"` + typ + `"` + fields + `}`
	}

	It("Should accept each file that an export writes", func(ctx SpecContext) {
		stand := c.applyTree(ctx, "testdata/format_1")[1].Project
		// A schematic that moves out of a project keeps the pages that it opens.
		c.write(ctx, func(tx gorp.Tx) error {
			list := defaults.Fill(log.Log{Name: "Pressures", Project: stand})
			if err := c.Log.NewWriter(tx).Create(ctx, &list); err != nil {
				return err
			}
			ref := defaults.Fill(schematic.OffPageReferenceNodeConfig{})
			ref.Page = schematic.Page{
				Type: schematic.PageTypeLog, Key: list.Key.String(),
			}
			site := schematic.Schematic{
				Name:    "Map of the site",
				Project: stand,
				Nodes: []schematic.Node{{
					Key: "a", Config: schematic.NodeConfig{Variant: ref},
				}},
			}
			w := c.Schematic.NewWriter(tx)
			if err := w.Create(ctx, &site); err != nil {
				return err
			}
			_, err := w.Apply(ctx, site.Key, schematic.NewRemoveAction(
				schematic.RemovePayload{Key: "project"},
			))
			return err
		})
		files, _ := MustSucceed2(c.applier().Export(
			ctx, c.db, session.Units{}, func(resource.ID) bool { return true },
		))
		written := lo.PickBy(contents(files), func(at, _ string) bool {
			return path.Ext(at) == ".json"
		})
		Expect(len(written)).To(BeNumerically(">", 30))
		wrong := make(map[string]string)
		for at, text := range written {
			if err := check(text); err != nil {
				wrong[at] = err.Error()
			}
		}
		Expect(wrong).To(BeEmpty())
	})

	It("Should name the form of the dates of a scale", func() {
		defs := MustSucceed(session.Schema(c.ImEx)).Defs
		Expect(defs["file.scale"].Properties).To(SatisfyAll(
			HaveKeyWithValue("calibrated", HaveField("Format", "date")),
			HaveKeyWithValue("due", HaveField("Format", "date")),
		))
	})

	It("Should hold each type but the ones that no tree holds", func() {
		formats := c.ImEx.Formats()
		// The entry of a channel holds its calculation.
		without := lo.PickBy(formats, func(typ string, f imex.Format) bool {
			return f.Definition == "" || typ == string(resource.TypeCalculation)
		})
		Expect(lo.Keys(without)).To(ConsistOf(
			"arc", "calculation",
			// An import refuses each type of task that a release removed.
			"sequence", "heartbeat", "opcScanner", "Rack State",
		))
		// A project has no Importer.
		Expect(MustSucceed(session.Schema(c.ImEx)).Properties["type"].Enum).
			To(HaveLen(len(formats) - len(without) + 1))
	})

	DescribeTable("Should accept", func(typ, fields string) {
		Expect(check(record(typ, fields))).To(Succeed())
	},
		Entry("a file with only what it must hold", "log", `"name":"Events"`),
		Entry("a channel that names none", "log",
			`"name":"Events","channels":[{"channel":0}]`),
		Entry("a variant of a list", "modbus_read",
			`"name":"Read","channels":[{"type":"coil","key":"a","address":1}]`),
		Entry("a record that is a union", "secret", `"name":"a","source":"file"`),
		Entry("a list with no calculation and no version for one", "channel",
			`"channels":[{"name":"a","data_type":"float32"}]`),
		Entry("a channel with a unit", "channel",
			`"channels":[{"name":"a","data_type":"float32","unit":"psi"}]`),
		Entry("a panel with a tab of another project", "panel",
			`"name":"Operations","root":{"variant":"leaf","tabs":[{`+
				`"variant":"resource","resource":{"type":"log","key":"Events",`+
				`"project":"Stand 3"}}]}`),
		Entry("a policy of a role", "policy",
			`"name":"Read logs","role":"Viewer","actions":["retrieve"],`+
				`"objects":[{"type":"log","key":""}]`),
		Entry("a page of a project", "schematic",
			`"name":"Feed","nodes":[{"key":"a","config":{`+
				`"variant":"off_page_reference","page":{"type":"schematic",`+
				`"key":"Supply","project":"Stand 3"}}}]`),
		Entry("a built-in record", "enumeration", `"name":"Pump","builtin":"Pump"`),
		Entry("a date that is a day", "scale",
			`"name":"PT-104","curve":{"type":"linear"},"due":"2026-11-03"`),
		Entry("a channel with a calculation", "channel",
			`"calculation_version":0,"channels":[{"name":"double",`+
				`"data_type":"float32","virtual":true,"calculation":{`+
				`"expression":"return supply * 2","operations":[{"type":"max",`+
				`"reset":"start"}],"primary":"supply"}}]`),
		Entry("the settings of a device", "ni_device",
			`"name":"Mod 1","identifier":"S3M1"`),
		Entry("a calculation with numbers older than a unit", "channel",
			`"calculation_version":0,"channels":[{"name":"double",`+
				`"data_type":"float32","calculation":{"expression":"return supply",`+
				`"units":[{"channel":"supply","unit":""}]}}]`),
		Entry("an Arc module with numbers older than a unit", "arc-module",
			`"name":"a","source":{"mode":"text"},`+
				`"units":[{"channel":"Feed.Pressure","unit":""}]`),
		Entry("an Arc with a task", "arc-automation",
			`"name":"a","source":{"mode":"text"},"task":{"auto_start":true}`),
		Entry("the retention rule of the whole Core", "retention_rule",
			`"keep":"365d","keep_longer":[]`),
		Entry("a channel with a retention rule", "channel",
			`"retention_version":0,"channels":[{"name":"a","data_type":"float32",`+
				`"retention":{"keep":"1d 12h","keep_longer":[{"keep":"forever"},`+
				`{"label":"Acceptance","keep":"180d"}]}}]`),
	)

	DescribeTable(
		"Should refuse",
		func(typ, fields, message string) {
			Expect(check(record(typ, fields))).To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"a record with no name",
			"log",
			`"channels":[]`,
			"missing property 'name'",
		),
		Entry("a field that no file holds", "log", `"name":"Events","chanels":[]`,
			"additional properties 'chanels' not allowed"),
		Entry("a date that is a time stamp", "scale",
			`"name":"PT-104","curve":{"type":"linear"},"due":1793664000000000000`,
			"/due': got number, want string"),
		Entry("a field of a device that a scan reads", "ni_device",
			`"name":"Mod 1","serial":"01A2B3C4"`,
			"additional properties 'serial' not allowed"),
		Entry("the key of the record", "log", `"name":"Events","key":"a"`,
			"additional properties 'key' not allowed"),
		Entry("a value of the wrong type", "log", `"name":"Events","channels":{}`,
			"at '/channels'"),
		Entry("a member that an enum lacks", "log",
			`"name":"Events","timestamp_precision":"many"`,
			"at '/timestamp_precision'"),
		Entry("a field of another variant", "modbus_read",
			`"name":"Read","channels":[{"type":"coil","key":"a","queue":1}]`,
			"at '/channels/0'"),
		Entry("a built-in record that no Core has", "enumeration",
			`"name":"Pump","builtin":"Sump"`, "at '/builtin'"),
		Entry("a field that another variant of the record holds", "secret",
			`"name":"a","source":"stored","filename":"a.pem"`,
			"additional properties 'filename' not allowed"),
		Entry("a field of an Arc that no file holds", "arc-automation",
			`"name":"a","source":{"mode":"text"},"reads":[]`,
			"additional properties 'reads' not allowed"),
		Entry("the key of a unit of an Arc", "arc-automation",
			`"name":"a","source":{"mode":"text"},`+
				`"units":[{"channel":"supply","unit":65535}]`,
			"at '/units/0/unit'"),
		Entry("the key of a unit of a calculation", "channel",
			`"calculation_version":0,"channels":[{"name":"double",`+
				`"data_type":"float32","calculation":{"expression":"return supply",`+
				`"units":[{"channel":"supply","unit":65535}]}}]`,
			"at '/channels/0/calculation/units/0/unit'"),
		Entry("the text of an Arc", "arc-automation",
			`"name":"a","source":{"mode":"text","text":{"raw":"a -> b"}}`,
			"additional properties 'text' not allowed"),
		Entry("the person whose draft a panel is", "panel",
			`"name":"Operations","owner":"a"`,
			"additional properties 'owner' not allowed"),
		Entry("the mark of a policy that every Core has", "policy",
			`"name":"Read all","internal":true`,
			"additional properties 'internal' not allowed"),
		Entry("the value of a secret", "secret",
			`"name":"a","source":"stored","value":"c2VjcmV0cw=="`,
			"additional properties 'value' not allowed"),
		Entry("the task of an Arc module", "arc-module",
			`"name":"a","source":{"mode":"text"},"task":{}`,
			"additional properties 'task' not allowed"),
		Entry("a list entry with a version", "color",
			`"colors":[{"version":1,"name":"Red","light":"#ff0000"}]`,
			"at '/colors/0'"),
		Entry("the channel of a calculation", "channel",
			`"calculation_version":0,"channels":[{"name":"double",`+
				`"data_type":"float32","calculation":{"expression":"return 1",`+
				`"output":"double"}}]`,
			"additional properties 'output' not allowed"),
		Entry("the number of a unit", "channel",
			`"channels":[{"name":"a","data_type":"float32","unit":1}]`,
			"at '/channels/0/unit'"),
		Entry("the units that a channel has had", "channel",
			`"channels":[{"name":"a","data_type":"float32","units":{"1":"psi"}}]`,
			"additional properties 'units' not allowed"),
		Entry("the data type of a calculation", "channel",
			`"calculation_version":0,"channels":[{"name":"double",`+
				`"data_type":"float32","calculation":{"expression":"return 1",`+
				`"data_type":"float32"}}]`,
			"additional properties 'data_type' not allowed"),
		Entry("a calculation of another version", "channel",
			`"calculation_version":7,"channels":[]`, "at '/calculation_version'"),
		Entry("a calculation with no version", "channel",
			`"channels":[{"name":"a","data_type":"float32"},{"name":"double",`+
				`"data_type":"float32","calculation":{"expression":"return 1"}}]`,
			"missing property 'calculation_version'"),
		Entry("a retention rule with no version", "channel",
			`"channels":[{"name":"a","data_type":"float32","retention":{`+
				`"keep":"30d","keep_longer":[]}}]`,
			"missing property 'retention_version'"),
		Entry("a retention rule with a time in words", "retention_rule",
			`"keep":"30 days","keep_longer":[]`, "at '/keep'"),
		Entry("a retention rule with a time in nanoseconds", "retention_rule",
			`"keep":2592000000000000,"keep_longer":[]`, "at '/keep'"),
		Entry("a retention rule that keeps no time", "retention_rule",
			`"keep_longer":[]`, "missing property 'keep'"),
		Entry("a retention rule that says nothing of ranges", "retention_rule",
			`"keep":"30d"`, "missing property 'keep_longer'"),
		Entry("a time in words for the data of a label", "retention_rule",
			`"keep":"30d","keep_longer":[{"label":"Acceptance","keep":"1 year"}]`,
			"at '/keep_longer/0/keep'"),
		Entry("a retention rule with a name", "retention_rule",
			`"name":"Site","keep":"30d","keep_longer":[]`,
			"additional properties 'name' not allowed"),
		Entry("the target of a retention rule", "retention_rule",
			`"target":"site","keep":"30d","keep_longer":[]`,
			"additional properties 'target' not allowed"),
	)

	DescribeTable("Should accept a file that holds no record", func(text string) {
		Expect(check(text)).To(Succeed())
	},
		Entry("the format of the tree", `{"format":1}`),
		Entry("the name of a folder", `{"name":"Feed A/B"}`),
		Entry("a project", `{"version":4,"type":"project","name":"Stand 3"}`),
		Entry("a folder with a retention rule", `{"retention_version":0,"name":"site",`+
			`"retention":{"keep":"30d","keep_longer":[]}}`),
		Entry("a project with a retention rule",
			`{"version":4,"type":"project","retention_version":0,"name":"Stand 3",`+
				`"retention":{"keep":"forever","keep_longer":[]}}`),
	)

	DescribeTable("Should refuse a file", func(text, message string) {
		Expect(check(text)).To(MatchError(ContainSubstring(message)))
	},
		Entry("with a format that no export writes today", `{"format":2}`,
			"at '': 'const' failed"),
		Entry("with no field", `{}`, "missing property 'name'"),
		Entry("of a folder with a retention rule that has no version",
			`{"name":"site","retention":{"keep":"30d","keep_longer":[]}}`,
			"missing property 'retention_version'"),
		Entry("of a project with a retention rule of another version",
			`{"version":4,"type":"project","retention_version":7,"name":"Stand 3",`+
				`"retention":{"keep":"30d","keep_longer":[]}}`, "at '/retention_version'"),
		Entry("of a folder with another field", `{"name":"Feed","color":"red"}`,
			"additional properties 'color' not allowed"),
		Entry("of a project of another version",
			`{"version":3,"type":"project","name":"Stand 3"}`, "at '/version'"),
		Entry("of a record of another version",
			`{"version":1,"type":"log","name":"Events"}`, "at '/version'"),
		Entry("of a type that no tree holds", `{"version":1,"type":"range"}`,
			"at '/type'"),
		Entry("of a calculation with no channel",
			`{"version":0,"type":"calculation","name":"double"}`, "at '/type'"),
	)

	DescribeTable("Should refuse a format that does not fit the schema of its record",
		func(format imex.Format, message string) {
			registry := imex.NewService()
			Expect(registry.RegisterImporter("log", formatImporter{format: format})).
				To(Succeed())
			Expect(session.Schema(registry)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("with a record that has no schema",
			imex.Format{Definition: "log.Missing"},
			`there is no schema "log.Missing"`),
		Entry("that takes away a field that the record lacks",
			imex.Format{Definition: "log.Log", Absent: []string{"chanels"}},
			`log.Log has no field "chanels" to take away`),
		Entry("that adds a field that the record has",
			imex.Format{
				Definition: "log.Log",
				Added:      map[string]*schemas.Schema{"channels": {}},
			},
			`log.Log has the added field "channels"`),
		Entry("with a text in a field that the record lacks",
			imex.Format{Definition: "log.Log", Text: imex.TextFile{
				Extension: ".arc",
				Path:      "source.text.raw",
				Union:     "source.mode",
				Variant:   "text",
			}},
			`the schema holds no variant "text" at source.mode`),
		Entry("with a text in a variant that the union lacks",
			imex.Format{Definition: "arc.Arc.module", Text: imex.TextFile{
				Extension: ".arc",
				Path:      "source.words.raw",
				Union:     "source.mode",
				Variant:   "words",
			}},
			`the schema holds no variant "words" at source.mode`),
	)
})
