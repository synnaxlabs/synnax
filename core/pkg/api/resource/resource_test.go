// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource_test

import (
	"fmt"
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiresource "github.com/synnaxlabs/synnax/pkg/api/resource"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resource", func() {
	var (
		term string
		lbl  label.Label
		rck  rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		term = "probe" + uuid.New().String()[:8]
		lbl = label.Label{Name: term, Color: labelColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).Create(ctx, &lbl)
		})).To(Succeed())
		rck = rack.Rack{Name: term + " rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &rck)
		})).To(Succeed())
	})

	Describe("Search", func() {
		It("Should return the matches of the types it searches, closest match first",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), lbl.ResourceID(), rck.ResourceID())
				Expect(search(AuthedCtx(ctx, u), apiresource.SearchRequest{
					SearchTerm: term,
					Types:      []resource.Type{resource.TypeLabel, resource.TypeRack},
				})).To(Equal(apiresource.SearchResponse{Resources: []resource.Resource{
					{ID: lbl.ResourceID(), Name: lbl.Name},
					{ID: rck.ResourceID(), Name: rck.Name},
				}}))
			},
		)

		It("Should leave out the matches that the caller cannot retrieve",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), lbl.ResourceID())
				Expect(search(AuthedCtx(ctx, u), apiresource.SearchRequest{
					SearchTerm: term,
					Types:      []resource.Type{resource.TypeLabel, resource.TypeRack},
				})).To(Equal(apiresource.SearchResponse{Resources: []resource.Resource{
					{ID: lbl.ResourceID(), Name: lbl.Name},
				}}))
			},
		)

		It("Should fill a page with channels when the caller cannot read the tasks",
			func(ctx SpecContext) {
				tsk := task.Task{
					Type: pagerduty.AlertTaskType,
					Rack: new(svc.Rack.EmbeddedKey),
					Name: term,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Task.NewWriter(tx).Create(ctx, &tsk)
				})).To(Succeed())
				channels := make([]channel.Channel, 3)
				for i := range channels {
					channels[i] = channel.Channel{
						Handle:   fmt.Sprintf("%s_%d", term, i),
						DataType: telem.Float64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Channel.NewWriter(tx).Create(ctx, &channels[i])
					})).
						To(Succeed())
				}
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), resource.ID{Type: resource.TypeChannel})
				res := MustSucceed(search(
					AuthedCtx(ctx, u),
					apiresource.SearchRequest{
						SearchTerm: term,
						Types: []resource.Type{
							resource.TypeChannel,
							resource.TypeTask,
						},
						Limit: 2,
					},
				))
				Expect(res.Resources).To(HaveLen(2))
				Expect(res.Resources).To(HaveEach(
					HaveField("ID.Type", resource.TypeChannel),
				))
			},
		)

		It("Should list only the resources that the caller can retrieve",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), rck.ResourceID())
				Expect(search(AuthedCtx(ctx, u), apiresource.SearchRequest{
					Types: []resource.Type{resource.TypeLabel, resource.TypeRack},
				})).To(Equal(apiresource.SearchResponse{Resources: []resource.Resource{
					{ID: rck.ResourceID(), Name: rck.Name},
				}}))
			},
		)

		Describe("By point", func() {
			// The channel is at AIN2 of the device, whose name holds term.
			var (
				ch  channel.Channel
				dev device.Device
				tsk task.Task
			)
			BeforeEach(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					ch = channel.Channel{
						Name:     "valve_" + uuid.New().String()[:8],
						DataType: telem.Float32T,
						Virtual:  true,
					}
					if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					dev = device.Device{
						Rack:       svc.Rack.EmbeddedKey,
						Name:       term + " left",
						Serial:     rand.Uint32() | 1,
						Connection: device.ConnectionUSB,
						Model:      device.ModelT7,
					}
					if err := svc.LabJack.Devices.NewWriter(tx).
						Create(ctx, &dev); err != nil {
						return err
					}
					tsk = task.Task{
						Name: "read " + term,
						Type: "labjack_read",
						Config: msgpack.EncodedJSON{
							"device": dev.Key,
							"channels": []any{map[string]any{
								"type": "analog", "key": "a", "port": "AIN2",
								"channel": ch.Key(),
							}},
						},
					}
					return svc.Task.NewWriter(tx).Create(ctx, &tsk)
				})).To(Succeed())
			})
			find := func(ctx SpecContext, u user.User, byPoint bool) []resource.Resource {
				GinkgoHelper()
				return MustSucceed(search(AuthedCtx(ctx, u), apiresource.SearchRequest{
					SearchTerm: term + " left ain2",
					Types:      []resource.Type{resource.TypeChannel},
					ByPoint:    byPoint,
				})).Resources
			}

			It("Should find a channel by its device and the address on it", func(
				ctx SpecContext,
			) {
				u := createUser(ctx)
				grant(
					ctx,
					u.ResourceID(),
					ch.ResourceID(),
					device.ResourceID(dev.Key),
					task.ResourceID(tsk.Key),
				)
				Expect(find(ctx, u, true)).To(Equal([]resource.Resource{
					{ID: ch.ResourceID(), Name: ch.Name},
				}))
				Expect(find(ctx, u, false)).To(BeEmpty())
			})

			It("Should match by no device and no task that the caller cannot retrieve",
				func(ctx SpecContext) {
					u := createUser(ctx)
					grant(
						ctx,
						u.ResourceID(),
						ch.ResourceID(),
						device.ResourceID(dev.Key),
					)
					Expect(find(ctx, u, true)).To(BeEmpty())
					u = createUser(ctx)
					grant(
						ctx,
						u.ResourceID(),
						ch.ResourceID(),
						task.ResourceID(tsk.Key),
					)
					Expect(find(ctx, u, true)).To(BeEmpty())
				},
			)
		})

		It("Should refuse an unknown type", func(ctx SpecContext) {
			u := createUser(ctx)
			Expect(search(
				AuthedCtx(ctx, u),
				apiresource.SearchRequest{
					SearchTerm: term,
					Types:      []resource.Type{"turbine"},
				},
			)).Error().To(MatchError(`types: unknown resource type "turbine"`))
		})
	})

	Describe("Retrieve", func() {
		It("Should return the names of the IDs when retrieve is granted",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), lbl.ResourceID(), rck.ResourceID())
				Expect(retrieve(
					AuthedCtx(ctx, u),
					apiresource.RetrieveRequest{
						IDs: []resource.ID{rck.ResourceID(), lbl.ResourceID()},
					},
				)).To(Equal(apiresource.RetrieveResponse{Resources: []resource.Resource{
					{ID: rck.ResourceID(), Name: rck.Name},
					{ID: lbl.ResourceID(), Name: lbl.Name},
				}}))
			},
		)

		It("Should leave out an ID that names no resource", func(ctx SpecContext) {
			u := createUser(ctx)
			missing := label.ResourceID(uuid.New())
			grant(ctx, u.ResourceID(), lbl.ResourceID(), missing)
			Expect(retrieve(
				AuthedCtx(ctx, u),
				apiresource.RetrieveRequest{IDs: []resource.ID{
					missing,
					lbl.ResourceID(),
				}},
			)).To(Equal(apiresource.RetrieveResponse{Resources: []resource.Resource{
				{ID: lbl.ResourceID(), Name: lbl.Name},
			}}))
		})

		It("Should deny the request when one resource cannot be retrieved",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), lbl.ResourceID())
				Expect(retrieve(
					AuthedCtx(ctx, u),
					apiresource.RetrieveRequest{
						IDs: []resource.ID{lbl.ResourceID(), rck.ResourceID()},
					},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)

		It("Should refuse an ID of an unknown type", func(ctx SpecContext) {
			u := createUser(ctx)
			grant(ctx, u.ResourceID(), resource.ID{Type: resource.TypeFramer, Key: "1"})
			Expect(retrieve(
				AuthedCtx(ctx, u),
				apiresource.RetrieveRequest{
					IDs: []resource.ID{{Type: resource.TypeFramer, Key: "1"}},
				},
			)).Error().To(MatchError(`ids: unknown resource type "framer"`))
		})

		It("Should deny an ID of an unknown type that is not granted",
			func(ctx SpecContext) {
				u := createUser(ctx)
				id := resource.ID{Type: resource.TypeFramer, Key: "1"}
				Expect(retrieve(
					AuthedCtx(ctx, u),
					apiresource.RetrieveRequest{IDs: []resource.ID{id}},
				)).Error().To(MatchError(access.Denied(
					u.ResourceID(),
					access.ActionRetrieve,
					id,
				).Error()))
			},
		)
	})
})

var _ = Describe("Calculation", func() {
	var (
		input, output channel.Channel
		calc          calculation.Calculation
	)
	BeforeEach(func(ctx SpecContext) {
		term := "calc_" + uuid.New().String()[:8]
		input = channel.Channel{
			Handle:   term + "_in",
			DataType: telem.Float64T,
			Virtual:  true,
		}
		output = channel.Channel{
			Handle:   term + "_out",
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &input)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &output)
		})).To(Succeed())
		calc = calculation.Calculation{
			Output:     output.Key(),
			Expression: "return " + input.Handle + " * 2",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &calc)
		})).To(Succeed())
	})

	It("Should return the name of a calculation that the caller can read", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(
			ctx,
			u.ResourceID(),
			calculation.ResourceID(calc.Key),
			input.ResourceID(),
			output.ResourceID(),
		)
		Expect(retrieve(
			AuthedCtx(ctx, u),
			apiresource.RetrieveRequest{
				IDs: []resource.ID{calculation.ResourceID(calc.Key)},
			},
		)).To(Equal(apiresource.RetrieveResponse{Resources: []resource.Resource{
			{ID: calculation.ResourceID(calc.Key), Name: output.Handle},
		}}))
	})

	DescribeTable("Should deny a calculation without naming the channel that the "+
		"caller cannot retrieve",
		func(ctx SpecContext, outputHidden bool) {
			u := createUser(ctx)
			visible, hidden := input, output
			if !outputHidden {
				visible, hidden = output, input
			}
			grant(
				ctx,
				u.ResourceID(),
				calculation.ResourceID(calc.Key),
				visible.ResourceID(),
			)
			Expect(retrieve(
				AuthedCtx(ctx, u),
				apiresource.RetrieveRequest{
					IDs: []resource.ID{calculation.ResourceID(calc.Key)},
				},
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(errors.Wrapf(
					access.ErrDenied,
					"subject %s cannot %s a record that it cannot retrieve",
					u.ResourceID(),
					access.ActionRetrieve,
				).Error()),
				Not(MatchError(ContainSubstring(hidden.ResourceID().String()))),
			))
		},
		Entry("when it cannot retrieve the output", true),
		Entry("when it cannot retrieve an input", false),
	)

	DescribeTable("Should return no calculation from a search",
		func(ctx SpecContext, withTerm bool) {
			u := createUser(ctx)
			grant(
				ctx,
				u.ResourceID(),
				resource.ID{Type: resource.TypeCalculation},
				resource.ID{Type: resource.TypeChannel},
			)
			term := ""
			if withTerm {
				term = output.Handle
			}
			Expect(search(AuthedCtx(ctx, u), apiresource.SearchRequest{
				SearchTerm: term,
				Types:      []resource.Type{resource.TypeCalculation},
			})).To(Equal(apiresource.SearchResponse{Resources: []resource.Resource{}}))
		},
		Entry("with the name of its output as the term", true),
		Entry("with no term", false),
	)
})

var labelColor = servicecolor.Ref{Variant: servicecolor.FixedRef{}}
