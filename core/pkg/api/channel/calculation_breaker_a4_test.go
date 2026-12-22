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
	"fmt"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	xjson "github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// clientOperation is an operation as a client sends and reads it in JSON, the only
// codec that the Core decodes requests with.
type clientOperation struct {
	Type     string         `json:"type"`
	Reset    uint32         `json:"reset,omitzero"`
	Duration telem.TimeSpan `json:"duration,omitzero"`
}

var _ = Describe("Old API breaker a4", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "breaker-a4-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeCalculation},
			resource.ID{Type: resource.TypeFramer},
			resource.ID{Type: resource.TypeGroup},
		)
	})
	// calculated returns a calculation of input that makes its own output.
	calculated := func(input channel.Channel) apicalculation.Input {
		return apicalculation.Input{
			Name: UniqueChannelName(),
			Calculation: calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", input.Name),
			},
		}
	}

	Describe("Wire round trip", func() {
		// roundTrip sends a create of a calculation with ops as a client encodes it,
		// then reads the calculation back as a client decodes it.
		roundTrip := func(ctx SpecContext, ops []clientOperation) []clientOperation {
			GinkgoHelper()
			input := createChannel(ctx, telem.Float32T)
			codec := xjson.Codec
			body := MustSucceed(codec.Encode(map[string]any{
				"calculations": []any{map[string]any{
					"name": UniqueChannelName(),
					"calculation": map[string]any{
						"expression": fmt.Sprintf("return %s * 2", input.Name),
						"operations": ops,
					},
				}},
			}))
			var req apicalculation.CreateRequest
			Expect(codec.Decode(body, &req)).To(Succeed())
			created := MustSucceed(createCalculations(AuthedCtx(ctx, u), req))
			Expect(created.Calculations).To(HaveLen(1))
			res := MustSucceed(retrieveCalculations(
				AuthedCtx(ctx, u),
				apicalculation.RetrieveRequest{Where: &calculation.Where{
					Key: &filter.Set[calculation.Key]{Eq: &created.Calculations[0].Key},
				}},
			))
			var read struct {
				Calculations []struct {
					Operations []clientOperation `json:"operations"`
				} `json:"calculations"`
			}
			Expect(codec.Decode(MustSucceed(codec.Encode(res)), &read)).To(Succeed())
			Expect(read.Calculations).To(HaveLen(1))
			return read.Calculations[0].Operations
		}
		type opsOf func(reset channel.Key) []clientOperation
		cases := map[string]opsOf{
			"min with a duration": func(channel.Key) []clientOperation {
				return []clientOperation{{Type: "min", Duration: 5 * telem.Second}}
			},
			"max with a reset": func(reset channel.Key) []clientOperation {
				return []clientOperation{{Type: "max", Reset: uint32(reset)}}
			},
			"avg with a duration and a reset": func(reset channel.Key) []clientOperation {
				return []clientOperation{{
					Type:     "avg",
					Reset:    uint32(reset),
					Duration: telem.Second,
				}}
			},
			"derivative": func(channel.Key) []clientOperation {
				return []clientOperation{{Type: "derivative"}}
			},
		}
		for name, ops := range cases {
			It(fmt.Sprintf("Should read back %s as sent", name), func(ctx SpecContext) {
				reset := createChannel(ctx, telem.BooleanT)
				sent := ops(reset.Key())
				Expect(roundTrip(ctx, sent)).To(Equal(sent))
			})
		}
	})

	Describe("Dispatch", func() {
		createOne := func(ctx SpecContext, input channel.Channel) calculation.Calculation {
			GinkgoHelper()
			return MustSucceed(createCalculations(
				AuthedCtx(ctx, u),
				apicalculation.CreateRequest{
					Calculations: []apicalculation.Input{calculated(input)},
				},
			)).Calculations[0]
		}

		It("Should set operations that a client sends as plain maps", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			c := createOne(ctx, input)
			body := MustSucceed(xjson.Codec.Encode(map[string]any{
				"key": c.Key.String(),
				"actions": []any{map[string]any{
					"type": "set",
					"set": map[string]any{
						"path": []string{"operations"},
						"value": []any{map[string]any{
							"type":     "avg",
							"duration": int64(telem.Second),
						}},
					},
				}},
			}))
			var req apicalculation.DispatchRequest
			Expect(xjson.Codec.Decode(body, &req)).To(Succeed())
			MustSucceed(dispatchCalculation(AuthedCtx(ctx, u), req))
			Expect(calculationOf(ctx, c.Output).Operations).To(Equal(
				[]calculation.Operation{{Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(telem.Second)},
				}}},
			))
		})

		It("Should set the expression and the operations in one dispatch", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			c := createOne(ctx, input)
			expression := fmt.Sprintf("return %s * 5", input.Name)
			ops := []calculation.Operation{{Variant: calculation.MinOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}}}
			MustSucceed(dispatchCalculation(
				AuthedCtx(ctx, u),
				apicalculation.DispatchRequest{
					Key: c.Key,
					Actions: []calculation.Action{
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{Expression: expression},
						),
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"operations"},
							Value: ops,
						}),
					},
				},
			))
			stored := calculationOf(ctx, c.Output)
			Expect(stored.Expression).To(Equal(expression))
			Expect(stored.Operations).To(Equal(ops))
		})
	})

	Describe("Batch positions", func() {
		// pathOf returns the path of the error of a create of inputs.
		pathOf := func(ctx SpecContext, inputs []apicalculation.Input) []string {
			GinkgoHelper()
			_, err := createCalculations(
				AuthedCtx(ctx, u),
				apicalculation.CreateRequest{Calculations: inputs},
			)
			pathErr, ok := errors.AsType[validate.PathError](err)
			Expect(ok).To(BeTrue(), "%v is a path error", err)
			return pathErr.Path
		}
		batch := func(input channel.Channel) []apicalculation.Input {
			out := make([]apicalculation.Input, 4)
			for i := range out {
				out[i] = calculated(input)
			}
			return out
		}

		It("Should give a bad name at each position of a batch its position", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			taken := createChannel(ctx, telem.Float32T)
			for at := range 4 {
				for _, name := range []string{"", "bad\x00name", taken.Name} {
					inputs := batch(input)
					inputs[at].Name = name
					Expect(pathOf(ctx, inputs)).To(
						Equal([]string{"calculations", strconv.Itoa(at), "name"}),
						"position %d, name %q",
						at,
						name,
					)
				}
			}
		})

		It("Should give a failed index of an output its calculation's position", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			for at := range 4 {
				inputs := batch(input)
				createNamedChannel(ctx, inputs[at].Name+"_time", telem.Float32T)
				Expect(pathOf(ctx, inputs)[:2]).
					To(Equal([]string{"calculations", strconv.Itoa(at)}))
			}
		})

		It("Should give a group error at each position its position", func(
			ctx SpecContext,
		) {
			input := createChannel(ctx, telem.Float32T)
			missing := uuid.New()
			for at := range 4 {
				inputs := batch(input)
				inputs[at].Group = &missing
				Expect(pathOf(ctx, inputs)).To(
					Equal([]string{"calculations", strconv.Itoa(at), "group"}),
					"position %d",
					at,
				)
			}
		})
	})
})
