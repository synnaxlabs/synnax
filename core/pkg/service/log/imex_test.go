// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// envelope unmarshals the wire-format envelope in raw.
func envelope(raw string) imex.Envelope {
	GinkgoHelper()
	var env imex.Envelope
	Expect(json.Unmarshal([]byte(raw), &env)).To(Succeed())
	return env
}

var _ = Describe("ImEx", func() {
	createLog := func(ctx SpecContext, l log.Log) log.Log {
		GinkgoHelper()
		l.Project = &proj.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		return l
	}

	DescribeTable(
		"Match",
		func(body map[string]any, expected bool) {
			Expect(svc.Match(body)).To(Equal(expected))
		},
		Entry("channels array", map[string]any{"channels": []any{}}, true),
		Entry(
			"channels not an array",
			map[string]any{"channels": map[string]any{}},
			false,
		),
		Entry("empty body", map[string]any{}, false),
		Entry("table markers", map[string]any{"layout": nil, "cells": nil}, false),
	)

	It("Should not require its channel links", func() {
		Expect(svc.RequiresLinks()).To(BeFalse())
	})

	It("Should name the channel of each entry as a link", func() {
		Expect(svc.Format("log").Links).To(ContainElement(imex.Link{
			Path: "channels.*.channel", Type: resource.TypeChannel,
		}))
	})

	Describe("Export", func() {
		It(
			"Should export a created log as a versioned envelope",
			func(ctx SpecContext) {
				l := createLog(ctx, defaults.Fill(log.Log{
					Name: "exported",
					Channels: []log.ChannelEntry{
						{
							Channel: ch1,
							Color:   fixedColor("#ff0000"),
						},
					},
					TimestampPrecision: 2,
					ChannelNamesHidden: true,
				}))
				env := MustSucceed(imexSvc.Export(ctx, db, l.ResourceID()))
				Expect(env.Version).To(Equal(versions.Latest))
				Expect(env.Type).To(Equal("log"))
				Expect(env.Name).To(Equal("exported"))

				wire := WireRoundTrip(env)
				decoded := MustSucceed(wire.Decode[log.Log]())
				Expect(decoded.Name).To(Equal("exported"))
				Expect(decoded.TimestampPrecision).To(Equal(uint8(2)))
				Expect(decoded.ChannelNamesHidden).To(BeTrue())
				Expect(decoded.Channels).To(HaveLen(1))
				Expect(decoded.Channels[0].Channel).To(Equal(ch1))
			},
		)

		It(
			"Should return not found when the log does not exist",
			func(ctx SpecContext) {
				id := resource.ID{
					Type: resource.TypeLog,
					Key:  uuid.New().String(),
				}
				Expect(
					imexSvc.Export(ctx, db, id),
				).Error().
					To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should return an error when the id key is not a valid UUID",
			func(ctx SpecContext) {
				id := resource.ID{Type: resource.TypeLog, Key: "not-a-uuid"}
				Expect(
					imexSvc.Export(ctx, db, id),
				).Error().
					To(MatchError(ContainSubstring("uuid")))
			},
		)
	})

	Describe("Import", func() {
		const v2Fixture = "versions/testdata/import_v2.json"

		importAndRetrieve := func(
			ctx SpecContext,
			env imex.Envelope,
		) (resource.ID, log.Log) {
			GinkgoHelper()
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, env,
					imex.ImportOptions{Parent: proj.ResourceID()})
				return err
			})).To(Succeed())
			Expect(id.Type).To(Equal(resource.TypeLog))
			key := MustSucceed(uuid.Parse(id.Key))
			var res log.Log
			Expect(
				svc.NewRetrieve().Where(log.MatchKeys(key)).Entry(&res).Exec(ctx, db),
			).
				To(Succeed())
			return id, res
		}

		It(
			"Should import a legacy v0 envelope, lifting bare channel keys forward",
			func(ctx SpecContext) {
				_, res := importAndRetrieve(ctx, envelope(fmt.Sprintf(`{
					"version": "0.0.0",
					"type": "log",
					"key": "660e8400-e29b-41d4-a716-446655440000",
					"name": "Test Log V0",
					"channels": [%d, %d, %d],
					"remoteCreated": true
				}`, ch1, ch2, ch3)))
				Expect(res.Name).To(Equal("Test Log V0"))
				Expect(res.Channels).To(HaveLen(3))
				Expect(res.Channels[0].Channel).To(Equal(ch1))
				Expect(res.Channels[1].Channel).To(Equal(ch2))
				Expect(res.Channels[2].Channel).To(Equal(ch3))
				Expect(res.Channels[0].Notation).To(Equal(notation.NotationStandard))
			},
		)

		It(
			"Should import a typeless v0 state through the body matcher",
			func(ctx SpecContext) {
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, envelope(fmt.Sprintf(`{
						"version": "0.0.0",
						"key": "770e8400-e29b-41d4-a716-446655440000",
						"channels": [%d, %d],
						"remoteCreated": false
					}`, ch4, ch5)),
						imex.ImportOptions{
							Filename: "Legacy Log.json",
							Parent:   proj.ResourceID(),
						})
					return err
				})).To(Succeed())
				Expect(id.Type).To(Equal(resource.TypeLog))
				key := MustSucceed(uuid.Parse(id.Key))
				var res log.Log
				Expect(
					svc.NewRetrieve().
						Where(log.MatchKeys(key)).
						Entry(&res).
						Exec(ctx, db),
				).
					To(Succeed())
				Expect(res.Name).To(Equal("Legacy Log"))
				Expect(res.Channels).To(HaveLen(2))
				Expect(res.Channels[0].Channel).To(Equal(ch4))
				Expect(res.Channels[1].Channel).To(Equal(ch5))
			},
		)

		It(
			"Should import a legacy v1 envelope carrying camelCase keys",
			func(ctx SpecContext) {
				_, res := importAndRetrieve(ctx, envelope(fmt.Sprintf(`{
					"version": "1.0.0",
					"type": "log",
					"key": "550e8400-e29b-41d4-a716-446655440000",
					"name": "Test Log V1",
					"channels": [
						{
							"channel": %d,
							"color": "#ff0000",
							"notation": "scientific",
							"precision": 2,
							"alias": "temp"
						},
						{
							"channel": %d,
							"color": "",
							"notation": "standard",
							"precision": -1,
							"alias": ""
						}
					],
					"remoteCreated": false,
					"timestampPrecision": 1,
					"showChannelNames": true,
					"showReceiptTimestamp": false
				}`, ch1, ch5)))
				Expect(res.Name).To(Equal("Test Log V1"))
				Expect(res.TimestampPrecision).To(Equal(uint8(1)))
				Expect(res.ChannelNamesHidden).To(BeFalse())
				Expect(res.TimestampsHidden).To(BeTrue())
				Expect(res.Channels).To(HaveLen(2))
				Expect(res.Channels[0].Channel).To(Equal(ch1))
				Expect(res.Channels[0].Color).To(Equal(fixedColor("#ff0000")))
				Expect(res.Channels[0].Notation).To(Equal(notation.NotationScientific))
				Expect(res.Channels[0].Precision).To(Equal(new(uint8(2))))
				Expect(res.Channels[0].Alias).To(Equal("temp"))
				Expect(res.Channels[1].Channel).To(Equal(ch5))
			},
		)

		It(
			"Should import a v2 envelope carrying snake_case keys",
			func(ctx SpecContext) {
				_, res := importAndRetrieve(ctx, envelope(fmt.Sprintf(`{
					"version": 2,
					"type": "log",
					"key": "11111111-2222-3333-4444-555555555555",
					"name": "Test Log V2",
					"channels": [
						{
							"channel": %d,
							"color": {"r": 127, "g": 29, "b": 29, "a": 1},
							"notation": "scientific",
							"precision": 2,
							"alias": "temp",
							"timestamp": {"format": "ISO", "tz": "UTC"}
						},
						{
							"channel": %d,
							"color": {"r": 0, "g": 0, "b": 0, "a": 0},
							"notation": "standard",
							"precision": -1,
							"alias": "",
							"timestamp": {"format": "", "tz": ""}
						}
					],
					"timestamp_precision": 1,
					"channel_names_hidden": false,
					"receipt_timestamp_hidden": true
				}`, ch1, ch5)))
				Expect(res.Name).To(Equal("Test Log V2"))
				Expect(res.TimestampPrecision).To(Equal(uint8(1)))
				Expect(res.ChannelNamesHidden).To(BeFalse())
				Expect(res.Channels).To(HaveLen(2))
				Expect(res.Channels[0].Channel).To(Equal(ch1))
				Expect(res.Channels[0].Color).To(Equal(fixedColor("#7f1d1d")))
				Expect(res.Channels[0].Notation).To(Equal(notation.NotationScientific))
				Expect(res.Channels[0].Precision).To(Equal(new(uint8(2))))
				Expect(res.Channels[0].Alias).To(Equal("temp"))
				Expect(
					res.Channels[0].TimestampConfig.Format,
				).To(Equal(telem.TimestampFormatISO))
				Expect(
					res.Channels[0].TimestampConfig.TimeZone,
				).To(Equal(telem.TimeZoneUTC))
				Expect(res.Channels[1].Channel).To(Equal(ch5))
				Expect(res.Channels[1].Color).To(BeNil())
			},
		)

		It("Should retrieve the imported log as a resource", func(ctx SpecContext) {
			id, l := importAndRetrieve(ctx, LoadEnvelope(v2Fixture))
			Expect(svc.Resources().Retrieve(ctx, db, []resource.ID{id})).
				To(ConsistOf(resource.Resource{ID: id, Name: l.Name}))
		})

		It(
			"Should give the imported log the parent project from the options",
			func(ctx SpecContext) {
				_, l := importAndRetrieve(ctx, LoadEnvelope(v2Fixture))
				Expect(l.Project).To(HaveValue(Equal(proj.Key)))
			},
		)

		It("Should reject a parent project that does not exist", func(ctx SpecContext) {
			missing := uuid.New()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(ctx, tx, LoadEnvelope(v2Fixture),
					imex.ImportOptions{Parent: project.ResourceID(missing)})
				return err
			})).To(MatchError(
				ContainSubstring(
					"project: project " + missing.String() + " does not exist",
				),
			))
		})

		It("Should reject a file of no tree with no project", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(
					ctx,
					tx,
					LoadEnvelope(v2Fixture),
					imex.ImportOptions{},
				)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("parent: must be a project")),
			))
		})

		It("Should reject a parent that is not a project", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(ctx, tx, LoadEnvelope(v2Fixture),
					imex.ImportOptions{Parent: resource.ID{Type: "group", Key: "g1"}})
				return err
			})).To(SatisfyAll(
				MatchError(ContainSubstring("parent: must be a project")),
				MatchError(ContainSubstring("validation error")),
			))
		})

		It(
			"Should name the imported log from the filename when the body has no name",
			func(ctx SpecContext) {
				raw := MustSucceed(os.ReadFile(v2Fixture))
				var body map[string]any
				Expect(json.Unmarshal(raw, &body)).To(Succeed())
				delete(body, "name")
				var env imex.Envelope
				Expect(
					json.Unmarshal(MustSucceed(json.Marshal(body)), &env),
				).To(Succeed())
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, env,
						imex.ImportOptions{
							Filename: "From File.json",
							Parent:   proj.ResourceID(),
						})
					return err
				})).To(Succeed())
				key := MustSucceed(uuid.Parse(id.Key))
				var res log.Log
				Expect(
					svc.NewRetrieve().
						Where(log.MatchKeys(key)).
						Entry(&res).
						Exec(ctx, db),
				).
					To(Succeed())
				Expect(res.Name).To(Equal("From File"))
			},
		)

		ItImports(func() Imports {
			return Imports{
				DB:      db,
				Service: imexSvc,
				Type:    "log",
				Path:    v2Fixture,
				Parent:  proj.ResourceID(),
			}
		})

		It(
			"Should refuse a group that is not in the parent project",
			func(ctx SpecContext) {
				g := svctestutil.CreateGroupInNewProject(ctx, db, projectSvc, groupSvc)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := imexSvc.Import(ctx, tx, LoadEnvelope(v2Fixture),
						imex.ImportOptions{Parent: proj.ResourceID(), Group: &g.Key})
					return err
				})).To(SatisfyAll(
					MatchError(ContainSubstring(fmt.Sprintf(
						"group: group %s is not in project %s", g.Key, proj.Key,
					))),
					MatchError(ContainSubstring("validation error")),
				))
				Expect(svc.NewRetrieve().
					Where(log.MatchGroups(g.Key)).
					Count(ctx, db)).To(BeZero())
			},
		)

		It(
			"Should return an error when a current-version body cannot be decoded",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := imexSvc.Import(
						ctx,
						tx,
						LoadEnvelope("versions/testdata/import_bad_v2.json"),
						imex.ImportOptions{Parent: proj.ResourceID()},
					)
					return err
				})).To(MatchError(ContainSubstring("decode")))
			},
		)
	})

	Describe("Round trip", func() {
		It(
			"Should preserve log content through export then import",
			func(ctx SpecContext) {
				original := createLog(ctx, defaults.Fill(log.Log{
					Name: "round-trip",
					Channels: []log.ChannelEntry{
						{
							Channel:   ch1,
							Alias:     "first",
							Precision: new(uint8(4)),
						},
						{Channel: ch2, Alias: "second"},
					},
					TimestampPrecision: 1,
					TimestampsHidden:   true,
				}))
				env := MustSucceed(imexSvc.Export(ctx, db, original.ResourceID()))
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())

				key := MustSucceed(uuid.Parse(id.Key))
				var res log.Log
				Expect(
					svc.NewRetrieve().
						Where(log.MatchKeys(key)).
						Entry(&res).
						Exec(ctx, db),
				).
					To(Succeed())
				// Import mints a fresh key and numbers the taken name and handle. All
				// else must round-trip intact.
				Expect(res.Key).ToNot(Equal(original.Key))
				Expect(res.Name).To(Equal("round-trip (1)"))
				Expect(res.Handle).To(Equal("round_trip_2"))
				original.Key, original.Name = res.Key, res.Name
				original.Handle = res.Handle
				Expect(res).To(Equal(original))
			},
		)

		DescribeTable(
			"Should keep a channel's named color only when the Core holds it",
			func(ctx SpecContext, held bool) {
				named := color.Named{
					Name:    "Custom",
					Project: &proj.Key,
					Light:   MustSucceed(xcolor.Parse("#123456")),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return colorSvc.NewWriter(tx).Create(ctx, &named)
				})).To(Succeed())
				ref := &color.Ref{Variant: color.NamedRef{Key: named.Key}}
				original := createLog(ctx, defaults.Fill(log.Log{
					Name:     "colored",
					Channels: []log.ChannelEntry{{Channel: ch1, Color: ref}},
				}))
				env := MustSucceed(imexSvc.Export(ctx, db, original.ResourceID()))
				if !held {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return colorSvc.NewWriter(tx).Delete(ctx, named.Key)
					})).To(Succeed())
				}
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res log.Log
				Expect(svc.NewRetrieve().
					Where(log.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				if held {
					Expect(res.Channels[0].Color).To(Equal(ref))
				} else {
					Expect(res.Channels[0].Color).To(BeNil())
				}
			},
			Entry("held", true),
			Entry("missing", false),
		)

		DescribeTable(
			"Should keep a text style only when the Core holds it",
			func(ctx SpecContext, held bool) {
				style := texttestutil.Create(ctx, db, textSvc, text.Style{
					Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
				})
				original := createLog(ctx, defaults.Fill(log.Log{
					Name:      "styled",
					TextStyle: texttestutil.Ref(style),
				}))
				env := MustSucceed(imexSvc.Export(ctx, db, original.ResourceID()))
				if !held {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return textSvc.NewWriter(tx).Delete(ctx, style.Key)
					})).To(Succeed())
				}
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res log.Log
				Expect(svc.NewRetrieve().
					Where(log.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				want := texttestutil.Builtin("Label")
				if held {
					want = texttestutil.Ref(style)
				}
				Expect(res.TextStyle).To(Equal(want))
			},
			Entry("held", true),
			Entry("missing", false),
		)
	})
})
