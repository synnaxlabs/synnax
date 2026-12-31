// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package framer serves the frame writer, iterator, and streamer over gRPC. It encodes
// and decodes frames with the frame codec.
package framer

import (
	"context"

	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/control"
	controlpb "github.com/synnaxlabs/x/control/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	telempb "github.com/synnaxlabs/x/telem/pb"
	"google.golang.org/grpc"
)

type (
	frameWriterRequestTranslator    struct{ codec *codec.Codec }
	frameWriterResponseTranslator   struct{}
	frameIteratorRequestTranslator  struct{ codec *codec.Codec }
	frameIteratorResponseTranslator struct {
		codec *codec.Codec
		errs  *errors.Codec
	}
	frameStreamerRequestTranslator struct {
		codec *codec.Codec
		// opened is true once the open request of the stream has passed.
		opened *bool
	}
	frameStreamerResponseTranslator struct{ codec *codec.Codec }
	framerWriterServerCore          = fgrpc.StreamServerCore[
		framer.WriterRequest,
		*WriterRequest,
		framer.WriterResponse,
		*WriterResponse,
	]
	frameIteratorServerCore = fgrpc.StreamServerCore[
		framer.IteratorRequest,
		*IteratorRequest,
		framer.IteratorResponse,
		*IteratorResponse,
	]
	frameStreamerServerCore = fgrpc.StreamServerCore[
		framer.StreamerRequest,
		*StreamerRequest,
		framer.StreamerResponse,
		*StreamerResponse,
	]
)

var (
	_ fgrpc.BackwardTranslator[framer.WriterRequest, *WriterRequest] = (*frameWriterRequestTranslator)(
		nil,
	)
	_ fgrpc.ForwardTranslator[framer.WriterResponse, *WriterResponse] = (*frameWriterResponseTranslator)(
		nil,
	)
	_ fgrpc.BackwardTranslator[framer.IteratorRequest, *IteratorRequest] = (*frameIteratorRequestTranslator)(
		nil,
	)
	_ fgrpc.ForwardTranslator[framer.IteratorResponse, *IteratorResponse] = (*frameIteratorResponseTranslator)(
		nil,
	)
	_ fgrpc.BackwardTranslator[framer.StreamerRequest, *StreamerRequest] = (*frameStreamerRequestTranslator)(
		nil,
	)
	_ fgrpc.ForwardTranslator[framer.StreamerResponse, *StreamerResponse] = (*frameStreamerResponseTranslator)(
		nil,
	)
)

func (t frameWriterRequestTranslator) Backward(
	_ context.Context,
	msg *WriterRequest,
) (framer.WriterRequest, error) {
	r := framer.WriterRequest{Command: framer.WriterCommand(msg.Command)}
	if msg.Config != nil {
		subj, err := controlpb.WriterSubjectFromPB(msg.Config.ControlSubject)
		if err != nil {
			return framer.WriterRequest{}, err
		}
		r.Config = writerConfigFromPB(msg.Config, subj)
		// The keys of a set authority command name a subset of the writer's channels,
		// and clients keep the codec state of the open command.
		if r.Command == framer.WriterCommandOpen {
			if err = t.codec.UpdateDecodeOnly(r.Config.Keys); err != nil {
				return framer.WriterRequest{}, err
			}
		}
	}
	if len(msg.Buffer) > 0 {
		fr, err := t.codec.Decode(msg.Buffer)
		if err != nil {
			return framer.WriterRequest{}, err
		}
		r.Frame = fr
		return r, nil
	}
	frm, err := telempb.FrameFromPB[channel.Key](msg.Frame)
	if err != nil {
		return framer.WriterRequest{}, err
	}
	r.Frame = framer.Frame{Frame: frm}
	return r, nil
}

// writerConfigFromPB returns the config that pb holds, with subject in place of the
// control subject of pb.
func writerConfigFromPB(
	pb *WriterConfig,
	subject control.WriterSubject,
) framer.WriterConfig {
	cfg := framer.WriterConfig{
		Keys:             channel.KeysFromUint32(pb.Keys),
		Start:            telem.TimeStamp(pb.Start),
		Mode:             framer.WriterMode(pb.Mode),
		Authorities:      pb.Authorities,
		EnableAutoCommit: pb.EnableAutoCommit,
		AutoIndexPersistInterval: telem.TimeSpan(
			pb.AutoIndexPersistInterval,
		),
		ControlSubject:    subject,
		ErrOnUnauthorized: pb.ErrOnUnauthorized,
		ArrivalTimed:      pb.ArrivalTimed,
		TimeOf:            channel.Key(pb.TimeOf),
		SkipsLate:         pb.SkipsLate,
	}
	if len(pb.TimeGroups) > 0 {
		cfg.TimeGroups = make([]channel.Keys, len(pb.TimeGroups))
		for i, g := range pb.TimeGroups {
			cfg.TimeGroups[i] = channel.KeysFromUint32(g.GetKeys())
		}
	}
	if len(pb.DataTypes) > 0 {
		cfg.DataTypes = make(
			map[channel.Key]telem.DataType,
			len(pb.DataTypes),
		)
		for k, dt := range pb.DataTypes {
			cfg.DataTypes[channel.Key(k)] = telem.DataType(dt)
		}
	}
	if len(pb.Units) > 0 {
		cfg.Units = make(map[channel.Key]string, len(pb.Units))
		for k, u := range pb.Units {
			cfg.Units[channel.Key(k)] = u
		}
	}
	cfg.UnitKeys = unitKeysFromPB(pb.UnitKeys)
	return cfg
}

func (frameWriterResponseTranslator) Forward(
	_ context.Context,
	msg framer.WriterResponse,
) (*WriterResponse, error) {
	late := make([]*LateSamples, 0, len(msg.Late))
	for _, l := range msg.Late {
		late = append(late, &LateSamples{
			Clock:   uint32(l.Clock),
			Keys:    l.Keys.Uint32(),
			Samples: l.Samples,
			Stamp:   int64(l.Stamp),
			Last:    int64(l.Last),
			Outcome: int32(l.Outcome),
		})
	}
	return &WriterResponse{
		Command:      int32(msg.Command),
		End:          int64(msg.End),
		Error:        errors.TranslatePayloadForward(msg.Err),
		Unauthorized: !msg.Authorized,
		Clocks:       msg.Clocks.Uint32(),
		Late:         late,
		Unsaved:      msg.Unsaved,
		SubjectKey:   msg.SubjectKey,
	}, nil
}

func (t frameIteratorRequestTranslator) Backward(
	ctx context.Context,
	msg *IteratorRequest,
) (framer.IteratorRequest, error) {
	bounds, err := telempb.TimeRangeFromPB(msg.Bounds)
	if err != nil {
		return framer.IteratorRequest{}, err
	}
	keys := channel.KeysFromUint32(msg.Keys)
	// Only the open request names keys, so the codec state never changes after it.
	if len(keys) > 0 {
		if err = t.codec.Update(ctx, keys); err != nil {
			return framer.IteratorRequest{}, err
		}
	}
	return framer.IteratorRequest{
		Command:    iterator.Command(msg.Command),
		Span:       telem.TimeSpan(msg.Span),
		Bounds:     bounds,
		Stamp:      telem.TimeStamp(msg.Stamp),
		Keys:       keys,
		ChunkSize:  msg.ChunkSize,
		Contiguous: msg.Contiguous,
		Units:      unitsFromPB(msg.Units),
	}, nil
}

func (t frameIteratorResponseTranslator) Forward(
	ctx context.Context,
	msg framer.IteratorResponse,
) (*IteratorResponse, error) {
	res := &IteratorResponse{
		Variant: int32(msg.Variant),
		Command: int32(msg.Command),
		Ack:     msg.Ack,
		Units:   unitsToPB(msg.Units),
	}
	if msg.Error != nil {
		res.Error = errors.TranslatePayloadForward(t.errs.Encode(msg.Error, false))
	}
	if msg.Variant != framer.IteratorResponseVariantData || msg.Frame.Empty() {
		return res, nil
	}
	if t.codec.Initialized() {
		buf, err := t.codec.Encode(ctx, msg.Frame)
		if err != nil {
			return nil, err
		}
		res.Buffer = buf
		return res, nil
	}
	frm, err := telempb.FrameToPB(msg.Frame.Frame)
	if err != nil {
		return nil, err
	}
	res.Frame = frm
	return res, nil
}

func (t frameStreamerRequestTranslator) Backward(
	ctx context.Context,
	msg *StreamerRequest,
) (framer.StreamerRequest, error) {
	rq := framer.StreamerRequest{
		Keys:             channel.KeysFromUint32(msg.Keys),
		UntimedKeys:      channel.KeysFromUint32(msg.UntimedKeys),
		DownsampleFactor: msg.DownsampleFactor,
		ThrottleRate:     telem.Rate(msg.ThrottleRateHz),
		ExcludeGroups:    msg.ExcludeGroups,
		AckRequested:     msg.AckRequested,
		MissedRequested:  msg.MissedRequested,
		Units:            unitsFromPB(msg.Units),
	}
	opened := *t.opened
	*t.opened = true
	// The relay applies the keys of the open request before its first frame, and those
	// of each later request at the first response whose Applied counts it.
	if opened {
		if err := t.codec.Stage(ctx, rq.Keys); err != nil {
			return framer.StreamerRequest{}, err
		}
		return rq, nil
	}
	if len(rq.Keys) == 0 {
		return rq, nil
	}
	if err := t.codec.Update(ctx, rq.Keys); err != nil {
		return framer.StreamerRequest{}, err
	}
	return rq, nil
}

func (t frameStreamerResponseTranslator) Forward(
	ctx context.Context,
	msg framer.StreamerResponse,
) (*StreamerResponse, error) {
	if err := t.codec.Apply(msg.Applied); err != nil {
		return nil, err
	}
	if t.codec.Initialized() {
		res := &StreamerResponse{
			Ack:    msg.Ack,
			Missed: msg.Missed,
			Units:  unitsToPB(msg.Units),
		}
		if msg.Frame.Empty() {
			return res, nil
		}
		buf, err := t.codec.Encode(ctx, msg.Frame)
		if err != nil {
			return nil, err
		}
		res.Buffer = buf
		return res, nil
	}
	frm, err := telempb.FrameToPB(msg.Frame.Frame)
	if err != nil {
		return nil, err
	}
	return &StreamerResponse{
		Frame:  frm,
		Ack:    msg.Ack,
		Missed: msg.Missed,
		Units:  unitsToPB(msg.Units),
	}, nil
}

func unitsFromPB(pb *UnitSelection) framer.UnitSelection {
	s := framer.UnitSelection{Stored: pb.GetStored()}
	if texts := pb.GetTexts(); len(texts) > 0 {
		s.Texts = make(map[channel.Key]string, len(texts))
		for k, text := range texts {
			s.Texts[channel.Key(k)] = text
		}
	}
	s.Keys = unitKeysFromPB(pb.GetKeys())
	return s
}

// unitKeysFromPB returns nil when keys names no unit. A key that does not fit in 16
// bits gives telem.UnknownUnit, which no channel has.
func unitKeysFromPB(keys map[uint32]uint32) map[channel.Key]uint16 {
	if len(keys) == 0 {
		return nil
	}
	units := make(map[channel.Key]uint16, len(keys))
	for k, key := range keys {
		units[channel.Key(k)] = uint16(min(key, uint32(telem.UnknownUnit)))
	}
	return units
}

// unitsToPB returns nil for a selection that names no unit.
func unitsToPB(s framer.UnitSelection) *UnitSelection {
	if s.IsZero() {
		return nil
	}
	pb := &UnitSelection{
		Stored: s.Stored,
		Texts:  make(map[uint32]string, len(s.Texts)),
		Keys:   make(map[uint32]uint32, len(s.Keys)),
	}
	for k, text := range s.Texts {
		pb.Texts[uint32(k)] = text
	}
	for k, key := range s.Keys {
		pb.Keys[uint32(k)] = uint32(key)
	}
	return pb
}

type writerServer struct{ *framerWriterServerCore }

func (f *writerServer) Exec(server FrameWriterService_ExecServer) error {
	return f.Handler(server.Context(), server)
}

func (f *writerServer) BindTo(reg grpc.ServiceRegistrar) {
	RegisterFrameWriterServiceServer(reg, f)
}

type iteratorServer struct{ *frameIteratorServerCore }

func (f *iteratorServer) Exec(stream FrameIteratorService_ExecServer) error {
	return f.Handler(stream.Context(), stream)
}

func (f *iteratorServer) BindTo(reg grpc.ServiceRegistrar) {
	RegisterFrameIteratorServiceServer(reg, f)
}

type streamerServer struct{ *frameStreamerServerCore }

func (f *streamerServer) Exec(stream FrameStreamerService_ExecServer) error {
	return f.Handler(stream.Context(), stream)
}

func (f *streamerServer) BindTo(reg grpc.ServiceRegistrar) {
	RegisterFrameStreamerServiceServer(reg, f)
}

// New binds the frame writer, iterator, and streamer to t. Their codecs resolve channel
// data types through channelResolver, and reject a frame that decodes to more than
// decodeLimit bytes. errs encodes the errors that they return.
func New(
	t *api.Transport,
	channelResolver codec.ChannelResolver,
	decodeLimit int64,
	errs *errors.Codec,
) fgrpc.BindableTransport {
	newCodec := func() *codec.Codec {
		return codec.NewDynamic(channelResolver, codec.WithDecodeLimit(decodeLimit))
	}
	ws := newWriterServer(newCodec, errs)
	is := newIteratorServer(newCodec, errs)
	ss := newStreamerServer(newCodec, errs)
	t.FrameStreamer = ss
	t.FrameWriter = ws
	t.FrameIterator = is
	return fgrpc.CompoundBindableTransport{ws, is, ss}
}

func newWriterServer(newCodec func() *codec.Codec, errs *errors.Codec) *writerServer {
	return &writerServer{
		framerWriterServerCore: &framerWriterServerCore{
			CreateTranslators: func() (
				fgrpc.BackwardTranslator[framer.WriterRequest, *WriterRequest],
				fgrpc.ForwardTranslator[framer.WriterResponse, *WriterResponse],
			) {
				codec := newCodec()
				return frameWriterRequestTranslator{codec: codec},
					frameWriterResponseTranslator{}
			},
			ServiceDesc: &FrameWriterService_ServiceDesc,
			Errors:      errs,
		},
	}
}

func newIteratorServer(
	newCodec func() *codec.Codec,
	errs *errors.Codec,
) *iteratorServer {
	return &iteratorServer{
		frameIteratorServerCore: &frameIteratorServerCore{
			CreateTranslators: func() (
				fgrpc.BackwardTranslator[framer.IteratorRequest, *IteratorRequest],
				fgrpc.ForwardTranslator[framer.IteratorResponse, *IteratorResponse],
			) {
				codec := newCodec()
				return frameIteratorRequestTranslator{codec: codec},
					frameIteratorResponseTranslator{codec: codec, errs: errs}
			},
			ServiceDesc: &FrameIteratorService_ServiceDesc,
			Errors:      errs,
		},
	}
}

func newStreamerServer(
	newCodec func() *codec.Codec,
	errs *errors.Codec,
) *streamerServer {
	return &streamerServer{
		frameStreamerServerCore: &frameStreamerServerCore{
			CreateTranslators: func() (
				fgrpc.BackwardTranslator[framer.StreamerRequest, *StreamerRequest],
				fgrpc.ForwardTranslator[framer.StreamerResponse, *StreamerResponse],
			) {
				codec := newCodec()
				return frameStreamerRequestTranslator{
						codec:  codec,
						opened: new(bool),
					},
					frameStreamerResponseTranslator{
						codec: codec,
					}
			},
			ServiceDesc: &FrameStreamerService_ServiceDesc,
			Errors:      errs,
		},
	}
}
