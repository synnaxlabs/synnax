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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("NameErrors", func() {
	var idx, data channel.Channel
	BeforeEach(func(ctx SpecContext) {
		idx = channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Leaseholder: 1,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &idx)
		})).To(Succeed())
		data = channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Float32T,
			LocalIndex:  idx.LocalKey,
			Leaseholder: 1,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
	})
	channelErr := func(key channel.Key) error {
		return cesium.ChannelError{
			Key: uint32(key),
			Err: errors.Wrap(validate.ErrValidation, "bad write"),
		}
	}

	It("Should name a channel by its record and wrap the error", func(
		ctx SpecContext,
	) {
		err := errors.Wrap(channelErr(idx.Key()), "write failed")
		named := svc.NameErrors(ctx, err, nil)
		Expect(named).To(MatchError(fmt.Sprintf(
			"write failed: channel %q: bad write: validation error",
			idx.Name,
		)))
		Expect(named).To(MatchError(validate.ErrValidation))
		Expect(named).To(MatchError(err))
		Expect(MustBeOk(errors.AsType[cesium.ChannelError](named)).Key).
			To(Equal(uint32(idx.Key())))
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf("write failed: channel %q: bad write", idx.Name),
		))
	})

	It("Should name the channel of a distribution channel error", func(
		ctx SpecContext,
	) {
		err := distchannel.Error{Key: idx.Key(), Err: errors.New("bad write")}
		Expect(svc.NameErrors(ctx, err, nil)).To(MatchError(
			fmt.Sprintf("channel %q: bad write", idx.Name),
		))
	})

	It("Should leave only the name of a channel whose error is the reference", func(
		ctx SpecContext,
	) {
		err := cesium.ChannelError{Key: uint32(idx.Key()), Err: validate.ErrValidation}
		named := svc.NameErrors(ctx, errors.Wrap(err, "write failed"), nil)
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf("write failed: channel %q", idx.Name),
		))
	})

	It("Should keep a key that no channel ever had", func(ctx SpecContext) {
		key := distchannel.NewKey(1, 64_000)
		err := channelErr(key)
		named := svc.NameErrors(ctx, err, nil)
		Expect(named).To(BeIdenticalTo(err))
		Expect(named).To(MatchError(fmt.Sprintf(
			"channel <%d>: bad write: validation error",
			key,
		)))
	})

	It("Should return the error of a channel that the caller cannot see", func(
		ctx SpecContext,
	) {
		err := channelErr(idx.Key())
		hidden := func(channel.Key) bool { return false }
		Expect(svc.NameErrors(ctx, err, hidden)).To(BeIdenticalTo(err))
	})

	It("Should name only the channels that the caller can see", func(
		ctx SpecContext,
	) {
		err := cesium.ChannelError{Key: uint32(idx.Key()), Err: channelErr(data.Key())}
		visible := func(k channel.Key) bool { return k == data.Key() }
		Expect(svc.NameErrors(ctx, err, visible)).To(MatchError(fmt.Sprintf(
			"channel <%d>: channel %q: bad write: validation error",
			idx.Key(),
			data.Name,
		)))
	})

	It("Should name the channels of every member of a join", func(ctx SpecContext) {
		missing := distchannel.NewKey(1, 64_001)
		err := errors.Join(channelErr(idx.Key()), channelErr(missing))
		named := svc.NameErrors(ctx, err, nil)
		Expect(named).To(MatchError(fmt.Sprintf(
			"channel %q: bad write: validation error\n"+
				"channel <%d>: bad write: validation error",
			idx.Name,
			missing,
		)))
		Expect(named).To(MatchError(validate.ErrValidation))
		Expect(MustBeOk(errors.AsType[cesium.ChannelError](named)).Key).
			To(Equal(uint32(idx.Key())))
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf(
				"channel %q: bad write\nchannel <%d>: bad write",
				idx.Name,
				missing,
			),
		))
	})

	It("Should name each channel of a channel error inside another", func(
		ctx SpecContext,
	) {
		err := cesium.ChannelError{
			Key: uint32(idx.Key()),
			Err: errors.Wrap(channelErr(data.Key()), "cannot delete the index"),
		}
		Expect(svc.NameErrors(ctx, err, nil)).To(MatchError(fmt.Sprintf(
			"channel %q: cannot delete the index: channel %q: bad write: "+
				"validation error",
			idx.Name,
			data.Name,
		)))
	})

	DescribeTable(
		"Should name each channel of a channel error inside one of the other kind",
		func(ctx SpecContext, nest func(outer, inner channel.Key) error) {
			Expect(svc.NameErrors(ctx, nest(data.Key(), idx.Key()), nil)).
				To(MatchError(fmt.Sprintf(
					"channel %q: channel %q: bad write",
					data.Name,
					idx.Name,
				)))
		},
		Entry(
			"a Cesium channel error inside a distribution one",
			func(outer, inner channel.Key) error {
				return distchannel.Error{Key: outer, Err: cesium.ChannelError{
					Key: uint32(inner),
					Err: errors.New("bad write"),
				}}
			},
		),
		Entry(
			"a distribution channel error inside a Cesium one",
			func(outer, inner channel.Key) error {
				return cesium.ChannelError{Key: uint32(outer), Err: distchannel.Error{
					Key: inner,
					Err: errors.New("bad write"),
				}}
			},
		),
	)

	It("Should name the error inside a path error", func(ctx SpecContext) {
		err := validate.PathedError(channelErr(data.Key()), "index")
		pathErr := MustBeOk(errors.AsType[validate.PathError](
			svc.NameErrors(ctx, err, nil),
		))
		Expect(pathErr.Path).To(Equal([]string{"index"}))
		Expect(pathErr.Err).To(MatchError(fmt.Sprintf(
			"channel %q: bad write: validation error",
			data.Name,
		)))
	})

	It("Should keep a key that the error prints only in its text", func(
		ctx SpecContext,
	) {
		err := errors.Wrapf(channelErr(data.Key()), "index <%d>", idx.Key())
		Expect(svc.NameErrors(ctx, err, nil)).To(MatchError(fmt.Sprintf(
			"index <%d>: channel %q: bad write: validation error",
			idx.Key(),
			data.Name,
		)))
	})

	It("Should return an error with no channel error unchanged", func(ctx SpecContext) {
		err := errors.New("no channel here")
		Expect(svc.NameErrors(ctx, err, nil)).To(BeIdenticalTo(err))
	})

	It("Should return nil for a nil error", func(ctx SpecContext) {
		Expect(svc.NameErrors(ctx, nil, nil)).To(Succeed())
	})
})

var _ = Describe("HasError", func() {
	DescribeTable(
		"Should report whether an error holds a channel error",
		func(err error, expected bool) {
			Expect(channel.HasError(err)).To(Equal(expected))
		},
		Entry(
			"a Cesium channel error",
			cesium.ChannelError{Key: 1, Err: errors.New("bad")},
			true,
		),
		Entry(
			"a distribution channel error",
			distchannel.Error{Key: 1, Err: errors.New("bad")},
			true,
		),
		Entry(
			"a wrapped channel error",
			errors.Wrap(distchannel.Error{Key: 1, Err: errors.New("bad")}, "write"),
			true,
		),
		Entry(
			"a join that holds a channel error",
			errors.Join(
				errors.New("other"),
				cesium.ChannelError{Key: 1, Err: errors.New("bad")},
			),
			true,
		),
		Entry("an error with no channel error", errors.New("no channel here"), false),
		Entry("nil", nil, false),
	)
})
