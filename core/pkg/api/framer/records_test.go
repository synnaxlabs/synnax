// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"encoding/json/v2"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svctext "github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// newReadout returns a readout that points at the channel and at nothing else.
func newReadout(key channel.Key) schematic.ReadoutNodeConfig {
	var readout schematic.ReadoutNodeConfig
	readout.SetDefaults()
	readout.Channel = key
	readout.TextStyle = texttestutil.Fixed(14, 400)
	readout.Label.TextStyle = texttestutil.Fixed(14, 400)
	return readout
}

// change makes a change to a readable and a denied record in one commit.
type change func(ctx SpecContext)

var _ = Describe("Change channels", func() {
	var (
		ch     channel.Channel
		client streamerClient
		// missedRequested sets whether open asks for missed markers.
		missedRequested bool
	)
	BeforeEach(func() { missedRequested = false })
	// find sets ch to the change channel with the given name.
	find := func(ctx SpecContext, name string) {
		GinkgoHelper()
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
	}
	// newUser creates a user that can retrieve ch and the granted records.
	newUser := func(ctx SpecContext, granted ...resource.ID) user.User {
		GinkgoHelper()
		return createUserGranted(
			ctx,
			append(svcframer.ResourceIDs(channel.Keys{ch.Key()}), granted...)...,
		)
	}
	// open opens a stream of ch as u.
	open := func(ctx SpecContext, u user.User) {
		GinkgoHelper()
		client = openStream(subjectCtx(ctx, u.ResourceID()), apiframer.StreamerRequest{
			Keys:            channel.Keys{ch.Key()},
			MissedRequested: missedRequested,
		})
	}
	// stream opens a stream of the change channel with the given name as a new user
	// that can retrieve the channel and the granted records.
	stream := func(ctx SpecContext, name string, granted ...resource.ID) user.User {
		GinkgoHelper()
		find(ctx, name)
		u := newUser(ctx, granted...)
		open(ctx, u)
		return u
	}
	// received returns the record of each sample in the next frame.
	received := func() []resource.ID {
		GinkgoHelper()
		return lo.Map(
			receiveSamples(client, ch.Key()),
			func(sample []byte, _ int) resource.ID {
				return MustSucceed(svc.Signals.Records()[ch.Key()].Of(sample))
			},
		)
	}
	createLabels := func(ctx SpecContext, labels ...label.Label) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).CreateMany(ctx, &labels)
		})).To(Succeed())
	}
	newLabel := func() label.Label {
		key := uuid.New()
		return label.Label{Key: key, Name: key.String(), Color: labelColor}
	}
	createVideos := func(ctx SpecContext, videos ...video.Video) {
		GinkgoHelper()
		p := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			for i := range videos {
				videos[i].Project = &p.Key
			}
			return svc.Video.NewWriter(tx).CreateMany(ctx, &videos)
		})).To(Succeed())
	}
	newVideo := func() video.Video {
		key := uuid.New()
		return video.Video{Key: key, Name: key.String()}
	}
	createColors := func(ctx SpecContext, named ...color.Named) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Color.NewWriter(tx).CreateMany(ctx, named)
		})).To(Succeed())
	}
	newColor := func() color.Named {
		GinkgoHelper()
		key := uuid.New()
		return color.Named{
			Key:   key,
			Name:  key.String(),
			Light: MustSucceed(xcolor.Parse("#ff0000")),
		}
	}
	createEnumerations := func(ctx SpecContext, enumerations ...enumeration.Enumeration) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Enumeration.NewWriter(tx).CreateMany(ctx, enumerations)
		})).To(Succeed())
	}
	newEnumeration := func() enumeration.Enumeration {
		key := uuid.New()
		return enumeration.Enumeration{Key: key, Name: key.String()}
	}
	createScales := func(ctx SpecContext, scales ...scale.Scale) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Scale.NewWriter(tx).CreateMany(ctx, scales)
		})).To(Succeed())
	}
	newScale := func() scale.Scale {
		key := uuid.New()
		return scale.Scale{
			Key:   key,
			Name:  key.String(),
			Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 1}},
		}
	}
	createStyles := func(ctx SpecContext, styles ...svctext.Style) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Text.NewWriter(tx).CreateMany(ctx, styles)
		})).To(Succeed())
	}
	newStyle := func() svctext.Style {
		key := uuid.New()
		return svctext.Style{Key: key, Name: key.String(), Size: 16, Weight: 600}
	}
	newRange := func(ctx SpecContext) ranger.Range {
		GinkgoHelper()
		r := ranger.Range{
			Key:  uuid.New(),
			Name: "change-channel",
			TimeRange: telem.TimeRange{
				Start: telem.SecondTS,
				End:   telem.SecondTS * 2,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Ranger.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	pairs := func(ranges ...ranger.Range) []metadata.Pair {
		out := make([]metadata.Pair, len(ranges))
		for i, r := range ranges {
			// The Gorp key of a pair joins the range and the key with "<--->".
			out[i] = metadata.Pair{Range: r.Key, Key: "a<--->b", Value: "value"}
		}
		return out
	}

	DescribeTable(
		"Should send a change only to a subject that can retrieve its record",
		func(
			ctx SpecContext,
			name string,
			prepare func(SpecContext) (resource.ID, change),
		) {
			readable, makeChange := prepare(ctx)
			stream(ctx, name, readable)
			makeChange(ctx)
			Expect(received()).To(Equal([]resource.ID{readable}))
		},
		Entry(
			"a label set",
			"sy_label_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label action",
			"sy_label_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label delete",
			"sy_label_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				createLabels(ctx, readable, denied)
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Label.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a named color set",
			"sy_color_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color action",
			"sy_color_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color delete",
			"sy_color_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				createColors(ctx, readable, denied)
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Color.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a video view action",
			"sy_video_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newVideo(), newVideo()
				return video.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createVideos(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a video view delete",
			"sy_video_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newVideo(), newVideo()
				createVideos(ctx, readable, denied)
				return video.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Video.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"an enumeration set",
			"sy_enumeration_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration action",
			"sy_enumeration_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration delete",
			"sy_enumeration_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				createEnumerations(ctx, readable, denied)
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Enumeration.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a scale set",
			"sy_scale_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newScale(), newScale()
				return scale.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createScales(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a scale action",
			"sy_scale_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newScale(), newScale()
				return scale.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createScales(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a scale delete",
			"sy_scale_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newScale(), newScale()
				createScales(ctx, readable, denied)
				return scale.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Scale.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a text style set",
			"sy_text_style_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newStyle(), newStyle()
				return svctext.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createStyles(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a text style action",
			"sy_text_style_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newStyle(), newStyle()
				return svctext.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createStyles(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a text style delete",
			"sy_text_style_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newStyle(), newStyle()
				createStyles(ctx, readable, denied)
				return svctext.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Text.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range metadata set",
			"sy_range_metadata_set",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.RangeMetadata.NewWriter(tx).Create(
							ctx,
							pairs(readable, denied)...,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range metadata action",
			"sy_range_metadata_action_set",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.RangeMetadata.NewWriter(tx).Create(
							ctx,
							pairs(readable, denied)...,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range metadata delete",
			"sy_range_metadata_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.RangeMetadata.NewWriter(tx).Create(
						ctx,
						pairs(readable, denied)...,
					)
				})).To(Succeed())
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.RangeMetadata.NewWriter(tx)
						for _, p := range pairs(readable, denied) {
							if err := w.Delete(ctx, p.Range, p.Key); err != nil {
								return err
							}
						}
						return nil
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a reference change",
			"sy_reference_change",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				virtual := func(name string) channel.Channel {
					return channel.Channel{
						Name:     name + "_" + uuid.New().String()[:8],
						DataType: telem.Float32T,
						Virtual:  true,
					}
				}
				readable := virtual("reference_readable")
				denied := virtual("reference_denied")
				proj := project.Project{Name: "reference-change"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
						return err
					}
					w := svc.Channel.NewWriter(tx)
					if err := w.Create(ctx, &readable); err != nil {
						return err
					}
					return w.Create(ctx, &denied)
				})).To(Succeed())
				valueNode := func(key string, ch channel.Key) schematic.Node {
					return schematic.Node{
						Key:    key,
						Config: schematic.NodeConfig{Variant: newReadout(ch)},
					}
				}
				// The subject cannot retrieve the schematic that holds both channels,
				// so the target alone decides what it gets.
				return readable.ResourceID(), func(ctx SpecContext) {
					GinkgoHelper()
					sch := schematic.Schematic{
						Name:    "reference-change",
						Project: &proj.Key,
						Nodes: []schematic.Node{
							valueNode("readable", readable.Key()),
							valueNode("denied", denied.Key()),
						},
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
					})).To(Succeed())
				}
			},
		),
	)

	It("Should send the reference changes of a deployed program", func(
		ctx SpecContext,
	) {
		chs := []channel.Channel{
			{Name: "deployed_in", DataType: telem.Float64T, Virtual: true},
			{Name: "deployed_out", DataType: telem.Float64T, Virtual: true},
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "deployed",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "deployed_in * 2.0 -> deployed_out"},
			}},
		}}}
		rk := rack.Rack{Name: "deployed"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			if err := svc.Rack.NewWriter(tx).Create(ctx, &rk); err != nil {
				return err
			}
			return svc.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		tsk := task.Task{
			Rack:   new(rk.Key),
			Name:   "deployed",
			Type:   arc.TaskType,
			Config: msgpack.EncodedJSON{"arc_key": a.Base().Key.String()},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		// The subject can read channels and tasks, but not drift records or Arcs.
		stream(
			ctx,
			"sy_reference_change",
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeTask},
		)
		MustSucceed(svc.Arc.DeployProgram(ctx, a.Base().Key, rk.Key))
		in, out := chs[0].ResourceID().String(), chs[1].ResourceID().String()
		var sent []string
		for !slices.Contains(sent, in) || !slices.Contains(sent, out) {
			res := MustSucceed(client.Receive())
			for _, series := range res.Frame.Get(ch.Key()).Series {
				for sample := range series.Samples() {
					sent = append(sent, string(sample))
				}
			}
		}
		// The task's compile can write its drift record before the deploy, so the task
		// target comes in any frame or in none.
		Expect(sent).To(HaveEach(BeElementOf(in, out, tsk.ResourceID().String())))
	})

	It("Should not send a reference change for a target the subject cannot read", func(
		ctx SpecContext,
	) {
		virtual := func(name string) channel.Channel {
			return channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		}
		hidden, shown := virtual(
			"reference_target_hidden",
		), virtual(
			"reference_target_shown",
		)
		proj := project.Project{Name: "reference-target"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			if err := svc.Channel.NewWriter(tx).Create(ctx, &hidden); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Create(ctx, &shown)
		})).To(Succeed())
		// The subject can retrieve schematics and only the shown channel.
		stream(
			ctx,
			"sy_reference_change",
			shown.ResourceID(),
			resource.ID{Type: resource.TypeSchematic},
		)
		createSchematic := func(name string, key channel.Key) {
			GinkgoHelper()
			sch := schematic.Schematic{
				Name:    name,
				Project: &proj.Key,
				Nodes: []schematic.Node{
					{
						Key:    "value",
						Config: schematic.NodeConfig{Variant: newReadout(key)},
					},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
			})).To(Succeed())
		}
		createSchematic("hidden target", hidden.Key())
		createSchematic("shown target", shown.Key())
		res := MustSucceed(client.Receive())
		var sent []string
		for _, series := range res.Frame.Get(ch.Key()).Series {
			for sample := range series.Samples() {
				sent = append(sent, string(sample))
			}
		}
		Expect(sent).To(Equal([]string{shown.ResourceID().String()}))
	})

	It(
		"Should send a reference change when a holder starts to write a channel it reads",
		func(
			ctx SpecContext,
		) {
			virtual := func(name string) channel.Channel {
				return channel.Channel{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
				}
			}
			used, sentinel := virtual(
				"reference_direction_used",
			), virtual(
				"reference_direction_sentinel",
			)
			proj := project.Project{Name: "reference-direction"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				if err := svc.Channel.NewWriter(tx).Create(ctx, &used); err != nil {
					return err
				}
				return svc.Channel.NewWriter(tx).Create(ctx, &sentinel)
			})).To(Succeed())
			stream(
				ctx,
				"sy_reference_change",
				resource.ID{Type: resource.TypeChannel},
				resource.ID{Type: resource.TypeSchematic},
			)
			next := func() []string {
				GinkgoHelper()
				res := MustSucceed(client.Receive())
				var sent []string
				for _, series := range res.Frame.Get(ch.Key()).Series {
					for sample := range series.Samples() {
						sent = append(sent, string(sample))
					}
				}
				return sent
			}
			createReading := func(name string, key channel.Key) schematic.Schematic {
				GinkgoHelper()
				sch := schematic.Schematic{
					Name:    name,
					Project: &proj.Key,
					Nodes: []schematic.Node{
						{
							Key:    "value",
							Config: schematic.NodeConfig{Variant: newReadout(key)},
						},
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
				})).To(Succeed())
				return sch
			}
			sch := createReading("direction", used.Key())
			Expect(next()).To(Equal([]string{used.ResourceID().String()}))
			var setpoint schematic.SetpointNodeConfig
			setpoint.SetDefaults()
			setpoint.CommandChannel = used.Key()
			setpoint.Label.TextStyle = texttestutil.Fixed(14, 400)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Schematic.NewWriter(tx).Apply(
					ctx,
					sch.Key,
					schematic.NewSetNodeAction(schematic.SetNodePayload{Node: schematic.Node{
						Key:    "setpoint",
						Config: schematic.NodeConfig{Variant: setpoint},
					}}),
				)
				return err
			})).To(Succeed())
			// The schematic now writes the channel as well as reading it.
			uses := MustSucceed(svc.Channel.Uses(ctx, db, []channel.Key{used.Key()}))[0]
			Expect(
				uses,
			).To(ContainElement(HaveField("Direction", channel.DirectionWrite)))
			createReading("sentinel", sentinel.Key())
			Expect(next()).To(Equal([]string{used.ResourceID().String()}))
		},
	)

	It("Should send a subject the changes to the policies of its role", func(
		ctx SpecContext,
	) {
		other := role.Role{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		u := stream(ctx, "sy_policy_set")
		own := policy.Policy{
			Role:    u.Role,
			Name:    uuid.New().String(),
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Name, denied.Role = uuid.New().String(), other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		// The policy that stream grants the user can reach the stream after it opens.
		var records []resource.ID
		Eventually(func() []resource.ID {
			records = received()
			return records
		}).WithTimeout(5 * time.Second).Should(ContainElement(own.ResourceID()))
		Expect(records).ToNot(ContainElement(denied.ResourceID()))
	}, SpecTimeout(10*time.Second))

	It("Should send a subject the deletes of the policies of its role", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		own := policy.Policy{
			Role:    u.Role,
			Name:    uuid.New().String(),
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Name, denied.Role = uuid.New().String(), other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, own.Key, denied.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{own.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should not send a narrowed session the policies of its role that it cannot "+
		"retrieve", func(ctx SpecContext) {
		find(ctx, "sy_policy_delete")
		other := role.Role{Name: uuid.New().String()}
		create := func(r role.Key) (p policy.Policy) {
			GinkgoHelper()
			p = policy.Policy{
				Role:    r,
				Name:    uuid.New().String(),
				Objects: []resource.ID{{Type: resource.TypeLabel}},
				Actions: []access.Action{access.ActionUpdate},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rbacSvc.Policy.NewWriter(tx, false).Create(ctx, &p)
			})).To(Succeed())
			return p
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		granted := create(other.Key)
		u := newUser(ctx, granted.ResourceID())
		own := create(u.Role)
		client = openStream(sessionCtx(ctx, auth.Session{
			Subject:    u.ResourceID(),
			Credential: uuid.New(),
			Scope: &auth.Scope{
				Name: "narrowed",
				Permissions: []auth.Permission{{
					Types:   []resource.Type{resource.TypeFramer, resource.TypePolicy},
					Actions: []access.Action{access.ActionRetrieve},
				}},
			},
		}), apiframer.StreamerRequest{Keys: channel.Keys{ch.Key()}})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, own.Key, granted.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{granted.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should send the delete of a policy that a role held at an earlier check", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		held := policy.Policy{
			Role:    u.Role,
			Name:    uuid.New().String(),
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		unrelated := held
		unrelated.Name, unrelated.Role = uuid.New().String(), other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &held); err != nil {
				return err
			}
			return w.Create(ctx, &unrelated)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
		})).To(Succeed())
		// The check of this delete no longer finds held among the policies of u.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, unrelated.Key)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, held.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{held.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should send the total after a frame of records that it drops", func(
		ctx SpecContext,
	) {
		readable := newLabel()
		find(ctx, "sy_label_action_set")
		open(ctx, newUser(ctx, label.ResourceID(readable.Key)))
		// A create before open can reach the stream after it, in place of the ack.
		createLabels(ctx, readable)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(readable.Key)}))
		// With no keys, no frame of ch passes until the next key update applies.
		Expect(client.Send(apiframer.StreamerRequest{AckRequested: true})).To(Succeed())
		ack := MustSucceed(client.Receive())
		Expect(ack.Ack).To(BeTrue())
		Expect(ack.Applied).To(Equal(1))
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:         channel.Keys{ch.Key()},
			AckRequested: true,
		})).To(Succeed())
		ack = MustSucceed(client.Receive())
		Expect(ack.Ack).To(BeTrue())
		Expect(ack.Applied).To(Equal(2))
		responses := make(chan apiframer.StreamerResponse, 16)
		c := client
		go func() {
			defer GinkgoRecover()
			for {
				res, err := c.Receive()
				if err != nil {
					close(responses)
					return
				}
				responses <- res
			}
		}()
		// The create of a label that the subject cannot retrieve leaves a frame with no
		// record, which Send drops. Each carries the total, so a carry of a dropped one
		// would add to the next.
		for range 10 {
			createLabels(ctx, newLabel())
		}
		var res apiframer.StreamerResponse
		Eventually(func(g Gomega) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Apply(
					ctx,
					readable.Key,
					label.NewSetAction(label.SetPayload{
						Path:  []string{"name"},
						Value: uuid.New().String(),
					}),
				)
			})).To(Succeed())
			g.Expect(responses).To(Receive(&res))
		}).WithTimeout(10 * time.Second).WithPolling(20 * time.Millisecond).
			Should(Succeed())
		Expect(res.Applied).To(Equal(2))
	}, SpecTimeout(15*time.Second))

	It("Should send the records of a channel that a key update adds", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_label_delete")
		deletes := ch
		find(ctx, "sy_label_action_set")
		readable := newLabel()
		open(ctx, newUser(
			ctx,
			label.ResourceID(readable.Key),
			svcframer.ResourceIDs(channel.Keys{deletes.Key()})[0],
		))
		// A create before open can reach the stream after it, in place of the ack.
		createLabels(ctx, readable)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(readable.Key)}))
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:         channel.Keys{ch.Key(), deletes.Key()},
			AckRequested: true,
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).Delete(ctx, readable.Key)
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Frame.Get(deletes.Key()).Series).
			ToNot(BeEmpty())
	}, SpecTimeout(10*time.Second))

	It("Should send a change to a built-in text style to every subject", func(
		ctx SpecContext,
	) {
		stream(ctx, "sy_text_style_action_set")
		denied, heading := newStyle(), svctext.Builtins()[1]
		createStyles(ctx, denied)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Text.NewWriter(tx).Apply(
				ctx,
				heading.Key,
				svctext.NewSetAction(
					svctext.SetPayload{Path: []string{"size"}, Value: 20},
				),
			)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{heading.ResourceID()}))
	})

	It("Should stop sending a record once a policy no longer allows it", func(
		ctx SpecContext,
	) {
		u := stream(ctx, "sy_label_set")
		p := MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeLabel},
		))
		first := newLabel()
		createLabels(ctx, first)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(first.Key)}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
		})).To(Succeed())
		removed, granted := newLabel(), newLabel()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			label.ResourceID(granted.Key),
		))
		createLabels(ctx, removed)
		createLabels(ctx, granted)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(granted.Key)}))
	})

	Describe("Calculations", func() {
		// settle returns once the commits before it have passed the relay of the change
		// channel with the given name, so a stream that opens after it gets none of
		// their changes.
		settle := func(ctx SpecContext, name string) {
			GinkgoHelper()
			find(ctx, name)
			probe, done := serveStream(rootCtx(ctx), apiframer.StreamerRequest{
				Keys: channel.Keys{ch.Key()},
			})
			marker := calculation.ResourceID(calculate(ctx, "return 1").Key)
			for !slices.ContainsFunc(
				receiveSamples(probe, ch.Key()),
				func(sample []byte) bool {
					return MustSucceed(svc.Signals.Records()[ch.Key()].Of(sample)) ==
						marker
				},
			) {
			}
			Expect(probe.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		}
		// changeSample is one sample of a change channel.
		type changeSample struct {
			Record resource.ID
			Text   string
		}
		// changes returns each sample in the next frame.
		changes := func() []changeSample {
			GinkgoHelper()
			return lo.Map(
				receiveSamples(client, ch.Key()),
				func(sample []byte, _ int) changeSample {
					return changeSample{
						Record: MustSucceed(
							svc.Signals.Records()[ch.Key()].Of(sample),
						),
						Text: string(sample),
					}
				},
			)
		}
		// links returns every calculation and the channels that the calculations link,
		// except secret.
		links := func(
			secret channel.Channel,
			calcs ...calculation.Calculation,
		) []resource.ID {
			ids := []resource.ID{{Type: resource.TypeCalculation}}
			for _, c := range calcs {
				for _, id := range svc.Calculation.Channels(c) {
					if id != channel.ResourceID(secret.Key()) {
						ids = append(ids, id)
					}
				}
			}
			return ids
		}

		It("Should send the set of an edited calculation to a subject with the "+
			"Driver role", func(ctx SpecContext) {
			c := calculate(ctx, times(createVirtual(ctx, telem.Float32T), 2))
			settle(ctx, "sy_calculation_set")
			u := MustSucceed(
				rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
					Name: "api-framer-driver-" + uuid.New().String(),
				}),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return userSvc.NewWriter(tx).
					SetRole(ctx, rbacSvc.Builtin.DriverKey, u.Key)
			})).To(Succeed())
			open(ctx, u)
			edit(ctx, c, times(createVirtual(ctx, telem.Float32T), 3))
			Expect(received()).To(Equal(
				[]resource.ID{calculation.ResourceID(c.Key)},
			))
		}, SpecTimeout(30*time.Second))

		DescribeTable(
			"Should send a change to a calculation only to a subject that can read "+
				"every channel that it links",
			func(ctx SpecContext, name string) {
				open := createVirtual(ctx, telem.Float32T)
				secret := createVirtual(ctx, telem.Float32T)
				readable := calculate(ctx, times(open, 2))
				denied := calculate(ctx, times(secret, 2))
				settle(ctx, name)
				stream(ctx, name, links(secret, readable, denied)...)
				edit(ctx, denied, times(secret, 3))
				edit(ctx, readable, times(open, 3))
				Expect(received()).To(Equal(
					[]resource.ID{calculation.ResourceID(readable.Key)},
				))
			},
			Entry(
				"a calculation set",
				"sy_calculation_set",
				SpecTimeout(30*time.Second),
			),
			Entry(
				"a calculation action",
				"sy_calculation_action_set",
				SpecTimeout(30*time.Second),
			),
		)

		DescribeTable(
			"Should not send the change that makes a calculation read a channel "+
				"that the subject cannot read",
			func(ctx SpecContext, name string) {
				open := createVirtual(ctx, telem.Float32T)
				secret := createVirtual(ctx, telem.Float32T)
				c := calculate(ctx, times(open, 2))
				witness := calculate(ctx, times(open, 4))
				settle(ctx, name)
				stream(ctx, name, links(secret, c, witness)...)
				edit(ctx, c, times(secret, 2))
				edit(ctx, witness, times(open, 5))
				got := changes()
				// A sample of the edit of c leaks the hidden read. A sample of the
				// create of c means the create reached the stream.
				for _, s := range got {
					Expect(s.Text).ToNot(
						ContainSubstring(times(secret, 2)),
						"the sample of %s leaks the hidden read",
						s.Record,
					)
				}
				Expect(got).To(
					ConsistOf(HaveField("Record", calculation.ResourceID(witness.Key))),
					"samples: %v",
					got,
				)
			},
			Entry(
				"a calculation set",
				"sy_calculation_set",
				SpecTimeout(30*time.Second),
			),
			Entry(
				"a calculation action",
				"sy_calculation_action_set",
				SpecTimeout(30*time.Second),
			),
		)

		// A subject who can retrieve a status gets it, whatever its owner.
		It("Should send the status of a calculation to a subject who can retrieve "+
			"statuses but not the calculation", func(ctx SpecContext) {
			in := createVirtual(ctx, telem.Float32T)
			c := calculate(ctx, times(in, 2))
			var output channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&output).
				Exec(ctx, db)).To(Succeed())
			st := calculation.StatusFromError(
				c.Key,
				output.Name,
				errors.New("undefined symbol: "+in.Name),
			)
			// The Core writes other statuses at any time, such as runtime reports, so
			// the subject can retrieve only this status.
			key := uuid.New().String()
			st.Key = key
			stream(ctx, "sy_status_set", status.ResourceID(key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, st)
			})).To(Succeed())
			Expect(st.Key).To(Equal(key), "the calculation already holds a status")
			Expect(received()).To(Equal([]resource.ID{status.ResourceID(st.Key)}))
		})

		It("Should send a missed marker to a stream that lags past the checks of its "+
			"changes, and keep the stream open", func(ctx SpecContext) {
			in := createVirtual(ctx, telem.Float32T)
			other := createVirtual(ctx, telem.Float32T)
			c := calculate(ctx, times(in, 2))
			find(ctx, "sy_calculation_action_set")
			u := newUser(ctx, links(other, c)...)
			lagging, done := serveStream(
				subjectCtx(ctx, u.ResourceID()),
				apiframer.StreamerRequest{
					Keys:            channel.Keys{ch.Key()},
					MissedRequested: true,
				},
			)
			// The stream reads nothing while more commits go by than its channel holds
			// checks for, so the frames that it buffered outlive their checks.
			edits := 2 * (relayBuffer + streamer.BufferSize)
			for i := range edits {
				edit(ctx, c, times(in, i+3))
			}
			// Each frame can bring a missed marker with it.
			responses := make(chan apiframer.StreamerResponse, 2*edits+2)
			go func() {
				defer close(responses)
				for {
					res, err := lagging.Receive()
					if err != nil {
						return
					}
					responses <- res
				}
			}()
			Eventually(responses).
				WithTimeout(10 * time.Second).
				Should(Receive(HaveField("Missed", BeTrue())))
			Expect(lagging.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		}, SpecTimeout(time.Minute))

		Describe("Channel actions", func() {
			type batch = actions.Scoped[channel.Key, channel.Action]
			setsCalculation := func(b batch) bool {
				return slices.ContainsFunc(b.Actions, func(a channel.Action) bool {
					return a.Set != nil &&
						slices.Equal(a.Set.Path, []string{"calculation"})
				})
			}
			createOn := func(ctx SpecContext, output, in channel.Channel) calculation.Key {
				GinkgoHelper()
				c := calculation.Calculation{
					Output:     output.Key(),
					Expression: times(in, 2),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Calculation.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
				return c.Key
			}
			rename := func(ctx SpecContext, witness channel.Channel) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).
						Rename(ctx, witness.Key(), UniqueChannelName(), false)
				})).To(Succeed())
			}
			// through receives up to a rename of witness, and returns the batches
			// before it. The stream can receive the batches of a commit from before it
			// opened, such as the create of witness, so only a rename marks a point in
			// the stream.
			through := func(witness channel.Channel) []batch {
				GinkgoHelper()
				var out []batch
				for {
					for _, sample := range receiveSamples(client, ch.Key()) {
						var b batch
						Expect(json.Unmarshal(sample, &b)).To(Succeed())
						if b.Key == witness.Key() && slices.ContainsFunc(
							b.Actions,
							func(a channel.Action) bool { return a.Rename != nil },
						) {
							return out
						}
						out = append(out, b)
					}
				}
			}
			// streamPast streams the channel action channel as a new user that can
			// retrieve witness and the granted records, then receives up to a rename of
			// witness, so that the stream holds no batch of a commit from before it
			// opened.
			streamPast := func(
				ctx SpecContext,
				witness channel.Channel,
				granted ...resource.ID,
			) {
				GinkgoHelper()
				stream(
					ctx,
					"sy_channel_action_set",
					append(granted, channel.ResourceID(witness.Key()))...,
				)
				rename(ctx, witness)
				through(witness)
			}

			It(
				"Should send only the calculated flag of an existing output to a "+
					"subject that cannot read its calculation",
				func(ctx SpecContext) {
					in := createVirtual(ctx, telem.Float32T)
					output := createVirtual(ctx, telem.Float32T)
					witness := createVirtual(ctx, telem.Float32T)
					streamPast(
						ctx,
						witness,
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
					)
					key := createOn(ctx, output, in)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Calculation.NewWriter(tx).Delete(ctx, key)
					})).To(Succeed())
					rename(ctx, witness)
					var calculated []any
					for _, b := range through(witness) {
						Expect(setsCalculation(b)).To(BeFalse())
						if b.Key != output.Key() {
							continue
						}
						for _, a := range b.Actions {
							Expect(a.Set).ToNot(BeNil())
							Expect(a.Set.Path).To(Equal([]string{"calculated"}))
							calculated = append(calculated, a.Set.Value)
						}
					}
					Expect(calculated).To(Equal([]any{true, false}))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the calculation of an existing output to a subject that "+
					"reads its calculation",
				func(ctx SpecContext) {
					in := createVirtual(ctx, telem.Float32T)
					output := createVirtual(ctx, telem.Float32T)
					witness := createVirtual(ctx, telem.Float32T)
					streamPast(
						ctx,
						witness,
						resource.ID{Type: resource.TypeCalculation},
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
					)
					createOn(ctx, output, in)
					rename(ctx, witness)
					Expect(through(witness)).To(ContainElement(SatisfyAll(
						HaveField("Key", output.Key()),
						Satisfy(setsCalculation),
					)))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the create of a new output with no calculation to a subject "+
					"that cannot read its calculation",
				func(ctx SpecContext) {
					in := createVirtual(ctx, telem.Float32T)
					witness := createVirtual(ctx, telem.Float32T)
					streamPast(ctx, witness, resource.ID{Type: resource.TypeChannel})
					c := calculate(ctx, times(in, 2))
					rename(ctx, witness)
					received := through(witness)
					Expect(received).To(ContainElement(SatisfyAll(
						HaveField("Key", c.Output),
						HaveField(
							"Actions",
							ContainElement(HaveField("Create", Not(BeNil()))),
						),
					)))
					Expect(received).ToNot(ContainElement(Satisfy(setsCalculation)))
				},
				SpecTimeout(30*time.Second),
			)
		})
	})

	Describe("Access changes", func() {
		var (
			u user.User
			// labels is the policy that lets u retrieve every label.
			labels policy.Policy
		)
		BeforeEach(func(ctx SpecContext) {
			find(ctx, "sy_label_set")
			u = newUser(ctx)
			labels = MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				rbacSvc,
				userSvc,
				u.Key,
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeLabel},
			))
		})
		// set sets the field at path of labels to value.
		set := func(ctx SpecContext, path string, value any) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rbacSvc.Policy.NewWriter(tx, false).Apply(
					ctx,
					labels.Key,
					policy.NewSetAction(
						policy.SetPayload{Path: []string{path}, Value: value},
					),
				)
			})).To(Succeed())
		}
		createLabel := func(ctx SpecContext) resource.ID {
			GinkgoHelper()
			l := newLabel()
			createLabels(ctx, l)
			return label.ResourceID(l.Key)
		}
		// missed expects the next response to be a missed marker that maps every record
		// channel to the zero range.
		missed := func() {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			Expect(res.Missed).To(BeTrue())
			Expect(res.Frame.Empty()).To(BeTrue())
			Expect(res.MissedRanges).To(HaveLen(len(svc.Signals.Records())))
			for key := range svc.Signals.Records() {
				Expect(res.MissedRanges).To(HaveKeyWithValue(key, telem.TimeRange{}))
			}
		}

		It("Should send no missed marker to a stream that did not ask for one", func(
			ctx SpecContext,
		) {
			open(ctx, u)
			first := createLabel(ctx)
			Expect(received()).To(Equal([]resource.ID{first}))
			next := newLabel()
			set(ctx, "objects", []resource.ID{first, label.ResourceID(next.Key)})
			createLabel(ctx)
			createLabels(ctx, next)
			Expect(received()).To(Equal([]resource.ID{label.ResourceID(next.Key)}))
		}, SpecTimeout(10*time.Second))

		Context("When the stream asks for missed markers", func() {
			BeforeEach(func() { missedRequested = true })

			It("Should send a missed marker after an access change", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				// The edit keeps the key of the policy.
				set(ctx, "objects", []resource.ID{first})
				createLabel(ctx)
				missed()
				set(ctx, "objects", []resource.ID{{Type: resource.TypeLabel}})
				back := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{back}))
				missed()
				again := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{again}))
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker for a change that keeps access", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				set(ctx, "name", "renamed")
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))

			It("Should send a missed marker once the role of the subject changes", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				other := role.Role{Name: uuid.New().String()}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
				})).To(Succeed())
				createLabel(ctx)
				missed()
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker while a role holds many policies", func(
				ctx SpecContext,
			) {
				// The index returns the policies of a large role in no fixed order.
				for range 40 {
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						u.Key,
						[]access.Action{access.ActionRetrieve},
						resource.ID{Type: resource.TypeLabel},
					))
				}
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))
		})
	})
})

// labelColor is the color of the labels that the specs create.
var labelColor = color.Ref{Variant: color.FixedRef{}}
