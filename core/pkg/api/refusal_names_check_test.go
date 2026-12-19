// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// writerClient is the client end of a writer stream.
type writerClient = freightertestutil.ClientStream[
	apiframer.WriterRequest,
	apiframer.WriterResponse,
]

var _ = Describe("Check: an API refusal names main's channel and kind", func() {
	var (
		holder  = control.Subject{Key: "holder", Name: "Holder"}
		refused = control.Subject{Key: "refused", Name: "Refused"}
		index   channel.Channel
		data    channel.Channel
		keys    channel.Keys
		root    user.User
		namer   *apichannel.Namer
	)
	BeforeEach(func(ctx SpecContext) {
		index = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data = channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		keys = channel.Keys{index.Key(), data.Key()}
		Expect(svc.User.NewRetrieve().
			Where(user.MatchRootUser(true)).
			Entry(&root).
			Exec(ctx, db)).To(Succeed())
		// The layer names the error a stream ends with through a namer of this config.
		namer = MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
			DB:      db,
			Channel: svc.Channel,
			RBAC:    svc.RBAC,
		}))
	})

	// hold opens a writer of the holder on held from 10s, open until the spec ends.
	hold := func(ctx SpecContext, held channel.Keys) {
		GinkgoHelper()
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: holder,
			Start:          10 * telem.SecondTS,
			Keys:           held,
			Authorities:    []control.Authority{200},
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
	}

	// write opens a writer through the API as the root user. It returns the client end
	// of the stream and the error that the stream ends with.
	write := func(
		ctx SpecContext,
		cfg apiframer.WriterConfig,
	) (*writerClient, <-chan error) {
		GinkgoHelper()
		client, server := freightertestutil.NewStreams[
			apiframer.WriterRequest,
			apiframer.WriterResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- apiLayer.Framer.Write(AuthedCtx(ctx, root), server) }()
		Expect(client.Send(apiframer.WriterRequest{Config: cfg})).To(Succeed())
		return client, done
	}

	// sent returns err as the client decodes it after the layer names it.
	sent := func(ctx SpecContext, err error) error {
		errs := api.NewErrorCodec()
		return errs.Decode(errs.Encode(namer.Name(ctx, root.ResourceID(), err), false))
	}

	DescribeTable("Should name the refused channel of a writer open",
		func(ctx SpecContext, held func() channel.Keys, named func() channel.Channel) {
			hold(ctx, held())
			client, done := write(ctx, apiframer.WriterConfig{
				ControlSubject:    refused,
				Keys:              keys,
				Start:             10 * telem.SecondTS,
				Authorities:       []uint32{100},
				ErrOnUnauthorized: true,
			})
			var err error
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(&err))
			Expect(client.CloseSend()).To(Succeed())
			got := sent(ctx, err)
			AddReportEntry("open refusal", got.Error())
			// The claim of the holder refuses the open first, from its start to the
			// end of time.
			reached := telem.TimeRange{
				Start: 10 * telem.SecondTS,
				End:   telem.TimeStampMax,
			}
			Expect(got).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(control.ErrHeld),
				MatchError(HavePrefix(fmt.Sprintf(
					"channel %q: cannot access time range %s because writer %s holds it",
					named().Name,
					reached,
					holder,
				))),
			))
		},
		Entry(
			"held on the index",
			func() channel.Keys { return keys },
			func() channel.Channel { return index },
		),
		Entry(
			"held on the data channel only",
			func() channel.Keys { return channel.Keys{data.Key()} },
			func() channel.Channel { return data },
		),
	)

	It("Should name the channel of a persist only write into a held range", func(
		ctx SpecContext,
	) {
		hold(ctx, keys)
		client, done := write(ctx, apiframer.WriterConfig{
			ControlSubject: refused,
			Keys:           keys,
			Start:          telem.SecondTS,
			Mode:           framer.WriterModePersistOnly,
		})
		Expect(client.Receive()).To(HaveField("Command", framer.WriterCommandOpen))
		Expect(client.Send(apiframer.WriterRequest{
			Command: framer.WriterCommandWrite,
			Frame: frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 11),
				telem.NewSeriesV[float32](1, 2),
			}),
		})).To(Succeed())
		Expect(client.Send(apiframer.WriterRequest{
			Command: framer.WriterCommandCommit,
		})).To(Succeed())
		res := MustSucceed(client.Receive())
		AddReportEntry("write refusal", res.Err.Data)
		Expect(api.NewErrorCodec().Decode(res.Err)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(control.ErrHeld),
			MatchError(HavePrefix(fmt.Sprintf(
				"channel %q: cannot write to time range ",
				index.Name,
			))),
			MatchError(ContainSubstring(fmt.Sprintf(
				"because writer %s holds it",
				holder,
			))),
		))
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
	})

	DescribeTable("Should name the refused channel of a delete over a held range",
		func(ctx SpecContext, held func() channel.Keys, named func() channel.Channel) {
			hold(ctx, held())
			bounds := (10 * telem.SecondTS).Range(13 * telem.SecondTS)
			err := post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
				Keys:   keys,
				Bounds: bounds,
			}, nil)
			AddReportEntry("delete refusal", err.Error())
			Expect(err).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(HavePrefix(fmt.Sprintf(
					"channel %q: cannot access time range %s because writer %s holds it",
					named().Name,
					bounds,
					holder,
				))),
			))
		},
		// A delete checks the data channels before their indexes.
		Entry(
			"held on the index and the data channel",
			func() channel.Keys { return keys },
			func() channel.Channel { return data },
		),
		Entry(
			"held on the data channel only",
			func() channel.Keys { return channel.Keys{data.Key()} },
			func() channel.Channel { return data },
		),
	)

	It("Should refuse a rename to a name that another channel holds", func() {
		err := post(rootToken, "/api/v1/channel/dispatch", map[string]any{
			"key": data.Key(),
			"actions": []map[string]any{
				{"type": "rename", "rename": map[string]any{"name": index.Name}},
			},
		}, nil)
		AddReportEntry("rename refusal", err.Error())
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(errors.Is(err, control.ErrUnauthorized)).To(BeFalse())
	})
})
