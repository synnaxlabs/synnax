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
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("NameErrors", func() {
	var ch, other channel.Channel
	BeforeEach(func(ctx SpecContext) {
		x := fixture{db: db, svc: svc}
		ch = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
		Expect(x.create(ctx, &ch)).To(Succeed())
		other = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float32T}
		Expect(x.create(ctx, &other)).To(Succeed())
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
		err := errors.Wrap(channelErr(ch.Key()), "write failed")
		named := svc.NameErrors(ctx, err, nil)
		Expect(named).To(MatchError(fmt.Sprintf(
			"write failed: channel %q: bad write: validation error",
			ch.Handle,
		)))
		Expect(named).To(MatchError(validate.ErrValidation))
		Expect(named).To(MatchError(err))
		Expect(MustBeOK(errors.AsType[cesium.ChannelError](named)).Key).
			To(Equal(uint32(ch.Key())))
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf("write failed: channel %q: bad write", ch.Handle),
		))
	})

	It("Should name the channel of a distribution channel error", func(
		ctx SpecContext,
	) {
		err := distchannel.Error{Key: ch.Key(), Err: errors.New("bad write")}
		Expect(svc.NameErrors(ctx, err, nil)).To(MatchError(
			fmt.Sprintf("channel %q: bad write", ch.Handle),
		))
	})

	It("Should leave only the name of a channel whose error is the reference", func(
		ctx SpecContext,
	) {
		err := cesium.ChannelError{Key: uint32(ch.Key()), Err: validate.ErrValidation}
		named := svc.NameErrors(ctx, errors.Wrap(err, "write failed"), nil)
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf("write failed: channel %q", ch.Handle),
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
		err := channelErr(ch.Key())
		hidden := func(channel.Key) bool { return false }
		Expect(svc.NameErrors(ctx, err, hidden)).To(BeIdenticalTo(err))
	})

	It("Should name only the channels that the caller can see", func(
		ctx SpecContext,
	) {
		err := cesium.ChannelError{Key: uint32(ch.Key()), Err: channelErr(other.Key())}
		visible := func(k channel.Key) bool { return k == other.Key() }
		Expect(svc.NameErrors(ctx, err, visible)).To(MatchError(fmt.Sprintf(
			"channel <%d>: channel %q: bad write: validation error",
			ch.Key(),
			other.Handle,
		)))
	})

	It("Should name the channels of every member of a join", func(ctx SpecContext) {
		missing := distchannel.NewKey(1, 64_001)
		err := errors.Join(channelErr(ch.Key()), channelErr(missing))
		named := svc.NameErrors(ctx, err, nil)
		Expect(named).To(MatchError(fmt.Sprintf(
			"channel %q: bad write: validation error\n"+
				"channel <%d>: bad write: validation error",
			ch.Handle,
			missing,
		)))
		Expect(named).To(MatchError(validate.ErrValidation))
		Expect(MustBeOK(errors.AsType[cesium.ChannelError](named)).Key).
			To(Equal(uint32(ch.Key())))
		Expect(errors.MessageWithout(named, validate.ErrValidation)).To(Equal(
			fmt.Sprintf(
				"channel %q: bad write\nchannel <%d>: bad write",
				ch.Handle,
				missing,
			),
		))
	})

	DescribeTable("Should name each channel of a channel error inside another",
		func(ctx SpecContext, wrap func() error, text string) {
			Expect(svc.NameErrors(ctx, wrap(), nil)).
				To(MatchError(fmt.Sprintf(text, ch.Handle, other.Handle)))
		},
		Entry("of Cesium, with text between them", func() error {
			return cesium.ChannelError{
				Key: uint32(ch.Key()),
				Err: errors.Wrap(channelErr(other.Key()), "cannot delete the channel"),
			}
		}, "channel %q: cannot delete the channel: channel %q: bad write: "+
			"validation error"),
		// A failed read of the stamps of ch, whose clock is other.
		Entry("of Cesium, with no text between them", func() error {
			return cesium.ChannelError{
				Key: uint32(ch.Key()),
				Err: cesium.ChannelError{
					Key: uint32(other.Key()),
					Err: errors.New("has no stamps for the samples in the range"),
				},
			}
		}, "channel %q: channel %q: has no stamps for the samples in the range"),
		Entry("of the distribution layer", func() error {
			return distchannel.Error{Key: ch.Key(), Err: channelErr(other.Key())}
		}, "channel %q: channel %q: bad write: validation error"),
	)

	It("Should name the error inside a path error", func(ctx SpecContext) {
		err := validate.PathedError(channelErr(other.Key()), "index")
		pathErr := MustBeOK(errors.AsType[validate.PathError](
			svc.NameErrors(ctx, err, nil),
		))
		Expect(pathErr.Path).To(Equal([]string{"index"}))
		Expect(pathErr.Err).To(MatchError(fmt.Sprintf(
			"channel %q: bad write: validation error",
			other.Handle,
		)))
	})

	It("Should keep a key that the error prints only in its text", func(
		ctx SpecContext,
	) {
		err := errors.Wrapf(channelErr(other.Key()), "index <%d>", ch.Key())
		Expect(svc.NameErrors(ctx, err, nil)).To(MatchError(fmt.Sprintf(
			"index <%d>: channel %q: bad write: validation error",
			ch.Key(),
			other.Handle,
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

var _ = Describe("ErrorKey", func() {
	DescribeTable(
		"Should return the key of the first channel error in an error",
		func(err error, expected channel.Key) {
			Expect(MustBeOK(channel.ErrorKey(err))).To(Equal(expected))
		},
		Entry(
			"a Cesium channel error",
			cesium.ChannelError{Key: 1, Err: errors.New("bad")},
			channel.Key(1),
		),
		Entry(
			"a distribution channel error",
			distchannel.Error{Key: 2, Err: errors.New("bad")},
			channel.Key(2),
		),
		Entry(
			"a wrapped channel error",
			errors.Wrap(distchannel.Error{Key: 3, Err: errors.New("bad")}, "write"),
			channel.Key(3),
		),
		Entry(
			"a join that holds a channel error",
			errors.Join(
				errors.New("other"),
				cesium.ChannelError{Key: 4, Err: errors.New("bad")},
			),
			channel.Key(4),
		),
		Entry(
			"a join that holds two channel errors",
			errors.Join(
				cesium.ChannelError{Key: 5, Err: errors.New("bad")},
				cesium.ChannelError{Key: 6, Err: errors.New("bad")},
			),
			channel.Key(5),
		),
	)
	DescribeTable(
		"Should report false for an error with no channel error",
		func(err error) {
			key, ok := channel.ErrorKey(err)
			Expect(ok).To(BeFalse())
			Expect(key).To(BeZero())
		},
		Entry("another error", errors.New("no channel here")),
		Entry("nil", nil),
	)
})
