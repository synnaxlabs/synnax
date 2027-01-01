// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"encoding/json/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		stand3, stand4 project.Project
		pressure       group.Group
	)
	createProject := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		return p
	}
	BeforeEach(func(ctx SpecContext) {
		stand3, stand4 = createProject(ctx), createProject(ctx)
		pressure = group.Group{
			Key:    uuid.New(),
			Name:   "pressure",
			Scope:  resource.TypeChannel,
			Parent: new(stand3.ResourceID()),
		}
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &pressure)).
			To(Succeed())
	})
	pathOf := func(err error) []string {
		pathErr, _ := errors.AsType[validate.PathError](err)
		return pathErr.Path
	}
	read := func(text string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
		return env
	}
	write := func(
		ctx context.Context,
		db *gorp.DB,
		svc *channel.Service,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		w, err := svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		var id resource.ID
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			id, err = w(ctx, tx, opts)
			return err
		})
		return id, err
	}
	importOne := func(
		ctx context.Context,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		return write(ctx, db, svc, env, opts)
	}
	in := func(p project.Project) imex.ImportOptions {
		return imex.ImportOptions{Tree: true, Parent: p.ResourceID()}
	}
	retrieve := func(ctx context.Context, id resource.ID) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(MustSucceed(channel.ParseKey(id.Key)))).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	const pt1 = `{
		"version": 3,
		"type": "channel",
		"name": "pt_1",
		"data_type": "float32",
		"virtual": true,
		"description": "Helium supply pressure",
		"unit": ""
	}`
	const inPsi = `{
		"version": 3,
		"type": "channel",
		"name": "pt_1",
		"data_type": "float32",
		"virtual": true,
		"description": "Helium supply pressure",
		"unit": "psi"
	}`

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeChannel))
		Expect(svc.Match(map[string]any{"name": "pt_1"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeChannel),
			HaveField("Version", versions.Latest),
			HaveField("List", "channels"),
			HaveField("Part", &imex.Part{
				Field:  "calculation",
				Type:   resource.TypeCalculation,
				Shared: []string{"name", "data_type"},
			}),
		))
	})

	Describe("Export", func() {
		It("Should write no key, group, or project", func(ctx SpecContext) {
			id := MustSucceed(importOne(ctx, read(pt1), imex.ImportOptions{
				Tree: true, Group: &pressure.Key,
			}))
			Expect(json.Marshal(MustSucceed(svc.Export(ctx, db, id)))).
				To(MatchJSON(pt1))
		})

		It("Should write each default", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
				Project:  &stand3.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(json.Marshal(MustSucceed(svc.Export(ctx, db, ch.ResourceID())))).
				To(MatchJSON(`{
					"version": 3,
					"type": "channel",
					"name": "` + ch.Name + `",
					"data_type": "float64",
					"virtual": false,
					"description": "",
					"unit": ""
				}`))
		})

		It("Should write the unit of new samples and no unit from before", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name:        "pt_1",
				DataType:    telem.Float32T,
				Virtual:     true,
				Description: "Helium supply pressure",
				Project:     &stand3.Key,
				Unit:        2,
				Units:       map[channel.UnitKey]string{0: "kPa", 1: "bar", 2: "psi"},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(json.Marshal(MustSucceed(svc.Export(ctx, db, ch.ResourceID())))).
				To(MatchJSON(inPsi))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			Expect(svc.Export(ctx, db, channel.ResourceID(1<<20+999))).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should refuse an ID that is not of a channel key", func(ctx SpecContext) {
			Expect(svc.Export(ctx, db, resource.ID{
				Type: resource.TypeChannel, Key: "pt_1",
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Lift", func() {
		It("Should return what an export of the channel has", func(ctx SpecContext) {
			Expect(json.Marshal(MustSucceed(svc.Lift(ctx, read(`{
				"version": 3,
				"type": "channel",
				"name": "pt_1",
				"data_type": "float32",
				"virtual": true,
				"description": "Helium supply pressure",
				"group": "`+pressure.Key.String()+`"
			}`))))).To(MatchJSON(pt1))
		})

		It("Should write the symbol of a unit that Synnax knows", func(
			ctx SpecContext,
		) {
			env := read(strings.Replace(inPsi, "psi", " PSI", 1))
			Expect(json.Marshal(MustSucceed(svc.Lift(ctx, env)))).To(MatchJSON(inPsi))
		})

		It("Should refuse a version that no export wrote", func(ctx SpecContext) {
			Expect(svc.Lift(ctx, read(`{
				"version": 99,
				"type": "channel",
				"name": "pt_1",
				"data_type": "float32"
			}`))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"version"})),
			))
		})
	})

	Describe("Create", func() {
		It("Should create the channel of an export under a new key", func(
			ctx SpecContext,
		) {
			first := MustSucceed(importOne(ctx, read(pt1), in(stand3)))
			env := WireRoundTrip(MustSucceed(svc.Export(ctx, db, first)))
			id := MustSucceed(importOne(ctx, env, in(stand4)))
			Expect(id).ToNot(Equal(first))
			got := retrieve(ctx, id)
			Expect(got.Handle).To(Equal("pt_1"))
			Expect(got.DataType).To(Equal(telem.Float32T))
			Expect(got.Virtual).To(BeTrue())
			Expect(got.Description).To(Equal("Helium supply pressure"))
		})

		It("Should give a new channel the unit of the file", func(ctx SpecContext) {
			env := read(strings.Replace(inPsi, "psi", " PSI", 1))
			id := MustSucceed(importOne(ctx, env, in(stand3)))
			got := retrieve(ctx, id)
			Expect(got.Unit).To(Equal(channel.UnlabeledUnit))
			Expect(got.Units).To(Equal(map[channel.UnitKey]string{0: "psi"}))
			Expect(json.Marshal(MustSucceed(svc.Export(ctx, db, id)))).
				To(MatchJSON(inPsi))
		})

		It("Should refuse a unit of two lines", func(ctx SpecContext) {
			env := read(strings.Replace(inPsi, "psi", `p\nsi`, 1))
			Expect(importOne(ctx, env, in(stand3))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"unit"})),
			))
		})

		It("Should place the channel in the project of its folder", func(
			ctx SpecContext,
		) {
			got := retrieve(ctx, MustSucceed(importOne(ctx, read(pt1), in(stand3))))
			Expect(got.Group).To(BeNil())
			Expect(got.Project).To(HaveValue(Equal(stand3.Key)))
		})

		It("Should place the channel of no project as global", func(ctx SpecContext) {
			name := UniqueChannelName()
			got := retrieve(ctx, MustSucceed(importOne(
				ctx,
				read(`{"version":3,"type":"channel","name":"`+name+
					`","data_type":"float32","virtual":true}`),
				imex.ImportOptions{Tree: true},
			)))
			Expect(got.Group).To(BeNil())
			Expect(got.Project).To(BeNil())
		})

		It("Should place the channel in the group and its project", func(
			ctx SpecContext,
		) {
			got := retrieve(ctx, MustSucceed(importOne(
				ctx,
				read(pt1),
				imex.ImportOptions{
					Tree: true, Parent: stand3.ResourceID(), Group: &pressure.Key,
				},
			)))
			Expect(got.Group).To(HaveValue(Equal(pressure.Key)))
			Expect(got.Project).To(HaveValue(Equal(stand3.Key)))
		})

		It("Should name the field of a taken name with no position", func(
			ctx SpecContext,
		) {
			MustSucceed(importOne(ctx, read(pt1), in(stand3)))
			Expect(importOne(ctx, read(pt1), in(stand3))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"name"})),
			))
		})

		It("Should refuse a file outside a tree", func(ctx SpecContext) {
			Expect(importOne(ctx, read(pt1), imex.ImportOptions{})).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					WithTransform(pathOf, Equal([]string{"type"})),
				))
		})

		It("Should refuse a parent that is not a project", func(ctx SpecContext) {
			Expect(importOne(ctx, read(pt1), imex.ImportOptions{
				Tree: true, Parent: resource.ID{Type: resource.TypeRack, Key: "1"},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"parent"})),
			))
		})
	})

	Describe("Update", func() {
		var id resource.ID
		BeforeEach(func(ctx SpecContext) {
			id = MustSucceed(importOne(ctx, read(pt1), in(stand3)))
		})
		update := func(
			ctx SpecContext, text string, opts imex.ImportOptions,
		) channel.Channel {
			GinkgoHelper()
			opts.Record = &id
			Expect(importOne(ctx, read(text), opts)).To(Equal(id))
			return retrieve(ctx, id)
		}

		It("Should write each changed field and keep the key", func(ctx SpecContext) {
			got := update(ctx, `{
				"version": 3,
				"type": "channel",
				"name": "pt_2",
				"data_type": "int64",
				"virtual": true,
				"description": "Oxygen supply pressure"
			}`, imex.ImportOptions{
				Tree: true, Parent: stand3.ResourceID(), Group: &pressure.Key,
			})
			Expect(got.Handle).To(Equal("pt_2"))
			Expect(got.DataType).To(Equal(telem.Int64T))
			Expect(got.Description).To(Equal("Oxygen supply pressure"))
			Expect(got.Group).To(HaveValue(Equal(pressure.Key)))
			Expect(got.Project).To(HaveValue(Equal(stand3.Key)))
		})

		It("Should move the channel out of its group", func(ctx SpecContext) {
			update(ctx, pt1, imex.ImportOptions{
				Tree: true, Parent: stand3.ResourceID(), Group: &pressure.Key,
			})
			got := update(ctx, pt1, in(stand3))
			Expect(got.Group).To(BeNil())
			Expect(got.Project).To(HaveValue(Equal(stand3.Key)))
		})

		It("Should move the channel to another project", func(ctx SpecContext) {
			Expect(update(ctx, pt1, in(stand4)).Project).
				To(HaveValue(Equal(stand4.Key)))
		})

		It("Should move the channel from a group to the top of another project", func(
			ctx SpecContext,
		) {
			update(ctx, pt1, imex.ImportOptions{
				Tree: true, Parent: stand3.ResourceID(), Group: &pressure.Key,
			})
			got := update(ctx, pt1, in(stand4))
			Expect(got.Group).To(BeNil())
			Expect(got.Project).To(HaveValue(Equal(stand4.Key)))
		})

		It("Should make the channel global", func(ctx SpecContext) {
			name := UniqueChannelName()
			got := update(ctx, `{"version":3,"type":"channel","name":"`+name+
				`","data_type":"float32","virtual":true}`,
				imex.ImportOptions{Tree: true},
			)
			Expect(got.Project).To(BeNil())
			Expect(got.Description).To(BeEmpty())
		})

		It("Should send nothing when nothing changed", func(ctx SpecContext) {
			rec := &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
			update(ctx, pt1, in(stand3))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should set the first unit and keep the samples from before", func(
			ctx SpecContext,
		) {
			got := update(ctx, inPsi, in(stand3))
			Expect(got.UnitText()).To(Equal("psi"))
			Expect(got.Units).To(HaveLen(1))
			Expect(update(ctx, inPsi, in(stand3))).To(Equal(got))
		})

		DescribeTable(
			"Should change the unit and keep the one of the old samples",
			func(
				ctx SpecContext, unit string,
			) {
				before := update(ctx, inPsi, in(stand3))
				got := update(ctx, strings.Replace(inPsi, "psi", unit, 1), in(stand3))
				Expect(got.UnitText()).To(Equal(unit))
				Expect(got.Units).To(HaveLen(2))
				Expect(got.Units).To(HaveKeyWithValue(before.Unit, "psi"))
			},
			Entry("to another one", "bar"),
			Entry("to none", ""),
		)

		It("Should refuse to change whether the channel is virtual", func(
			ctx SpecContext,
		) {
			opts := in(stand3)
			opts.Record = &id
			Expect(importOne(ctx, read(`{
				"version": 3,
				"type": "channel",
				"name": "pt_1",
				"data_type": "float32",
				"virtual": false
			}`), opts)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"virtual"})),
			))
		})

		It("Should name the field of a taken name with no position", func(
			ctx SpecContext,
		) {
			MustSucceed(importOne(ctx, read(`{
				"version": 3,
				"type": "channel",
				"name": "pt_2",
				"data_type": "float32",
				"virtual": true
			}`), in(stand3)))
			opts := in(stand3)
			opts.Record = &id
			Expect(importOne(ctx, read(`{
				"version": 3,
				"type": "channel",
				"name": "pt_2",
				"data_type": "float32",
				"virtual": true
			}`), opts)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				WithTransform(pathOf, Equal([]string{"name"})),
			))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			opts := in(stand3)
			opts.Record = new(channel.ResourceID(1<<20 + 999))
			Expect(importOne(ctx, read(pt1), opts)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should change the data type of a calculated channel", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: node.DB}))
			var outputs channel.Keys
			svc := openService(ctx, node, channel.ServiceConfig{
				Outputs: func(context.Context, gorp.Snapshot) (channel.Keys, error) {
					return outputs, nil
				},
			})
			opts := imex.ImportOptions{Tree: true}
			id := MustSucceed(write(ctx, node.DB, svc, read(pt1), opts))
			outputs = channel.Keys{MustSucceed(channel.ParseKey(id.Key))}
			opts.Record = &id
			Expect(write(ctx, node.DB, svc, read(`{
				"version": 3,
				"type": "channel",
				"name": "pt_1",
				"data_type": "float64",
				"virtual": true
			}`), opts)).To(Equal(id))
			var got channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(outputs...)).
				Entry(&got).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(got.DataType).To(Equal(telem.Float64T))
		})
	})

	DescribeTable("WithoutPosition",
		func(err error, message string, path []string) {
			got := channel.WithoutPosition(err)
			Expect(got).To(MatchError(message))
			pathErr, _ := errors.AsType[validate.PathError](got)
			Expect(pathErr.Path).To(Equal(path))
		},
		Entry("removes the position of a field",
			validate.PathedError(errors.New("taken"), "0", "name"),
			"name: taken", []string{"name"},
		),
		Entry("removes a path that is only the position",
			validate.PathedError(errors.New("taken"), "0"), "taken", nil,
		),
		Entry("keeps a path with no position",
			validate.PathedError(errors.New("taken"), "group"),
			"group: taken", []string{"group"},
		),
		Entry("keeps an error with no path", errors.New("taken"), "taken", nil),
	)

	DescribeTable("InFile",
		func(err error, message string) {
			Expect(channel.InFile(err)).To(MatchError(message))
		},
		Entry("gives the handle the field that holds it in a file",
			validate.PathedError(errors.New("taken"), "0", "handle"), "name: taken",
		),
		Entry("keeps another field",
			validate.PathedError(errors.New("taken"), "0", "unit"), "unit: taken",
		),
		Entry("keeps an error with no path", errors.New("taken"), "taken"),
	)
})
