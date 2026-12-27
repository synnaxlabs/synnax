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
	"regexp"
	"slices"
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
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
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
		holder  = control.Subject{Name: "Holder"}
		refused = control.WriterSubject{Name: "Refused"}
		// data and other are the channels of keys, other the first one.
		data  channel.Channel
		other channel.Channel
		keys  channel.Keys
		root  user.User
		namer *apichannel.Namer
	)
	BeforeEach(func(ctx SpecContext) {
		create := func(ch *channel.Channel) {
			GinkgoHelper()
			*ch = channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
		}
		create(&other)
		create(&data)
		keys = channel.Keys{other.Key(), data.Key()}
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

	// printed is the pattern of a subject in an error: its name, then the key that the
	// Core made.
	printed := func(name string) string {
		return regexp.QuoteMeta("["+name+"]") + "<[0-9a-f-]{36}>"
	}

	// hold opens a writer of the holder in mode on held from 10s, open until the spec
	// ends.
	hold := func(ctx SpecContext, held channel.Keys, mode framer.WriterMode) {
		GinkgoHelper()
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: holder,
			Start:          10 * telem.SecondTS,
			Keys:           held,
			Authorities:    []control.Authority{200},
			Mode:           mode,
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
		return errs.Decode(
			errs.Encode(
				namer.Name(ctx, rbactestutil.Subject(root.ResourceID()), err),
				false,
			),
		)
	}

	DescribeTable("Should name the refused channel of a writer open",
		func(ctx SpecContext, held func() channel.Keys, named func() channel.Channel) {
			hold(ctx, held(), framer.WriterModePersistStream)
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
			Expect(got).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(control.ErrHeld),
				MatchError(MatchRegexp(
					"^channel %q: %s has no control authority - it is currently held "+
						"by %s",
					named().Name,
					printed(refused.Name),
					printed(holder.Name),
				)),
			))
		},
		Entry(
			"held on both channels",
			func() channel.Keys { return keys },
			func() channel.Channel { return other },
		),
		Entry(
			"held on the second channel only",
			func() channel.Keys { return channel.Keys{data.Key()} },
			func() channel.Channel { return data },
		),
	)

	It("Should name the channel of a persist only write into a held range", func(
		ctx SpecContext,
	) {
		held := channel.Keys{data.Key()}
		hold(ctx, held, framer.WriterModePersistStream)
		client, done := write(ctx, apiframer.WriterConfig{
			ControlSubject: refused,
			Keys:           held,
			Start:          telem.SecondTS,
			Mode:           framer.WriterModePersistOnly,
		})
		opened := MustSucceed(client.Receive())
		Expect(opened.Command).To(Equal(framer.WriterCommandOpen))
		Expect(opened.Clocks).To(HaveLen(1))
		Expect(client.Send(apiframer.WriterRequest{
			Command: framer.WriterCommandWrite,
			Frame: frame.NewMulti(slices.Concat(opened.Clocks, held), []telem.Series{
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
				data.Name,
			))),
			MatchError(MatchRegexp(
				"because writer %s holds it",
				printed(holder.Name),
			)),
		))
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
	})

	DescribeTable("Should name the refused channel of a delete over a held range",
		func(ctx SpecContext, held func() channel.Keys, named func() channel.Channel) {
			hold(ctx, held(), framer.WriterModePersistOnly)
			start := 10 * telem.SecondTS
			err := post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
				Keys:   keys,
				Bounds: start.Range(13 * telem.SecondTS),
			}, nil)
			AddReportEntry("delete refusal", err.Error())
			Expect(err).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(MatchRegexp(
					"^channel %q: cannot access time range %s because writer %s holds it",
					named().Name,
					// The holder wrote nothing, so it holds only its start.
					regexp.QuoteMeta(start.Range(start+1).String()),
					printed(holder.Name),
				)),
			))
		},
		Entry(
			"held on both channels",
			func() channel.Keys { return keys },
			func() channel.Channel { return other },
		),
		Entry(
			"held on the second channel only",
			func() channel.Keys { return channel.Keys{data.Key()} },
			func() channel.Channel { return data },
		),
	)

	It("Should name the channel of a delete over a recording and newer data", func(
		ctx SpecContext,
	) {
		key := data.Key()
		// record opens a writer of data and commits a sample at from.
		record := func(from telem.TimeStamp) *framer.Writer {
			GinkgoHelper()
			w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: holder,
				Start:          from,
				Keys:           channel.Keys{key},
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[key], key},
				[]telem.Series{telem.NewSeriesV(from), telem.NewSeriesV[float32](1)},
			))).To(BeTrue())
			MustCommit(w)
			return w
		}
		Expect(record(20 * telem.SecondTS).Close()).To(Succeed())
		DeferClose(record(10 * telem.SecondTS))
		// The delete takes no sample until the first one of the recording is saved.
		Eventually(func() error {
			return post(rootToken, "/api/v1/frame/delete", apiframer.DeleteRequest{
				Keys:   channel.Keys{key},
				Bounds: telem.TimeRangeMax,
			}, nil)
		}).Should(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(HavePrefix(fmt.Sprintf("channel %q: ", data.Name))),
			MatchError(ContainSubstring(fmt.Sprintf(
				"the channel also holds newer data from %v", 20*telem.SecondTS,
			))),
		))
	})

	It("Should refuse a rename to a name that another channel holds", func() {
		err := post(rootToken, "/api/v1/channel/dispatch", map[string]any{
			"key": data.Key(),
			"actions": []map[string]any{
				{"type": "rename", "rename": map[string]any{"name": other.Name}},
			},
		}, nil)
		AddReportEntry("rename refusal", err.Error())
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(errors.Is(err, control.ErrUnauthorized)).To(BeFalse())
	})
})
