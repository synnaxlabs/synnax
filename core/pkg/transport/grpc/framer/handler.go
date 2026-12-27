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
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/framer/link"
	controlpb "github.com/synnaxlabs/x/control/pb"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	telempb "github.com/synnaxlabs/x/telem/pb"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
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

// Backward implements fgrpc.BackwardTranslator. It takes a message of a writerStream,
// so msg.Sent is on the clock of this host.
func (t frameWriterRequestTranslator) Backward(
	_ context.Context,
	msg *WriterRequest,
) (framer.WriterRequest, error) {
	r, err := t.translate(msg)
	if err != nil || msg.Sent == 0 {
		return r, err
	}
	setEventTimes(r.Frame, telem.TimeSpan(msg.Sent), msg.Ages)
	return r, nil
}

// setEventTimes sets the event time of each series of fr to its age in ages before
// sent. A series with a negative age keeps an unknown event time.
func setEventTimes(fr framer.Frame, sent telem.TimeSpan, ages map[uint32]int64) {
	for i, s := range fr.RawSeries() {
		age := ages[uint32(fr.RawKeyAt(i))]
		if age < 0 {
			continue
		}
		s.EventTime = sent - telem.TimeSpan(age)
		fr.SetRawSeriesAt(i, s)
	}
}

func (t frameWriterRequestTranslator) translate(
	msg *WriterRequest,
) (framer.WriterRequest, error) {
	r := framer.WriterRequest{Command: framer.WriterCommand(msg.Command)}
	if msg.Config != nil {
		subj, err := controlpb.WriterSubjectFromPB(msg.Config.ControlSubject)
		if err != nil {
			return framer.WriterRequest{}, err
		}
		keys := channel.KeysFromUint32(msg.Config.Keys)
		r.Config = framer.WriterConfig{
			Keys:             keys,
			Start:            telem.TimeStamp(msg.Config.Start),
			Mode:             framer.WriterMode(msg.Config.Mode),
			Authorities:      msg.Config.Authorities,
			EnableAutoCommit: msg.Config.EnableAutoCommit,
			AutoIndexPersistInterval: telem.TimeSpan(
				msg.Config.AutoIndexPersistInterval,
			),
			ControlSubject:    subj,
			ErrOnUnauthorized: msg.Config.ErrOnUnauthorized,
			ArrivalTimed:      msg.Config.ArrivalTimed,
			TimeOf:            channel.Key(msg.Config.TimeOf),
			SkipsLate:         msg.Config.SkipsLate,
		}
		if len(msg.Config.TimeGroups) > 0 {
			r.Config.TimeGroups = make([]channel.Keys, len(msg.Config.TimeGroups))
			for i, g := range msg.Config.TimeGroups {
				r.Config.TimeGroups[i] = channel.KeysFromUint32(g.GetKeys())
			}
		}
		if len(msg.Config.DataTypes) > 0 {
			r.Config.DataTypes = make(
				map[channel.Key]telem.DataType,
				len(msg.Config.DataTypes),
			)
			for k, dt := range msg.Config.DataTypes {
				r.Config.DataTypes[channel.Key(k)] = telem.DataType(dt)
			}
		}
		// The keys of a set authority command name a subset of the writer's channels,
		// and clients keep the codec state of the open command.
		if r.Command == framer.WriterCommandOpen {
			t.codec.UpdateDecodeOnly(keys)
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
		res := &StreamerResponse{Ack: msg.Ack, Missed: msg.Missed}
		if msg.Frame.Empty() {
			return res, nil
		}
		res.Sent, res.Ages = agesOf(msg.Frame)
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
	res := &StreamerResponse{Frame: frm, Ack: msg.Ack, Missed: msg.Missed}
	res.Sent, res.Ages = agesOf(msg.Frame)
	return res, nil
}

const (
	// minAge is the age that a series must reach before a response names it.
	minAge = 100 * telem.Millisecond
	// unknownAge is the age on the wire of a series whose event time is unknown.
	unknownAge = -1
)

// agesOf returns the uptime now and the age of each channel of fr at that time, as a
// StreamerResponse holds them. It returns zero when no series has an event time, and
// no ages when every one is known and below minAge. A channel with more than one series
// takes the age of the newest event, or an unknown age when one of them is.
func agesOf(fr framer.Frame) (sent int64, ages map[uint32]int64) {
	known, unknown := false, false
	oldest := telem.TimeSpanMax
	for s := range fr.Series() {
		if s.EventTime == 0 {
			unknown = true
			continue
		}
		known = true
		oldest = min(oldest, s.EventTime)
	}
	if !known {
		return 0, nil
	}
	now := telem.TimeSpan(xtime.Uptime())
	if !unknown && now-oldest < minAge {
		return int64(now), nil
	}
	ages = make(map[uint32]int64)
	for key, s := range fr.Entries() {
		age := int64(unknownAge)
		if s.EventTime != 0 {
			age = int64(max(now-s.EventTime, 0))
		}
		if last, ok := ages[uint32(key)]; ok {
			age = min(age, last)
		}
		ages[uint32(key)] = age
	}
	return int64(now), ages
}

type writerServer struct {
	*framerWriterServerCore
	ins alamos.Instrumentation
}

func (f *writerServer) Exec(server FrameWriterService_ExecServer) error {
	stream, err := f.newStream(server)
	if err != nil {
		return err
	}
	return f.Handler(server.Context(), stream)
}

// writerStream is the stream of a writer. It moves the sent of each request to the
// clock of this host, and handles the echoes.
type writerStream struct {
	FrameWriterService_ExecServer
	receiver *link.Receiver[*WriterRequest]
	// answersEchoes is true once the client told that it answers an echo request.
	answersEchoes bool
	// mu guards Send, since an echo request goes out beside the responses.
	mu sync.Mutex
}

func (f *writerServer) newStream(
	server FrameWriterService_ExecServer,
) (*writerStream, error) {
	s := &writerStream{FrameWriterService_ExecServer: server}
	receiver, err := link.NewReceiver(link.Config[*WriterRequest]{
		Receive: server.Recv,
		RequestEcho: func() {
			err := s.Send(&WriterResponse{EchoRequested: true})
			// The end of the stream ends its context, and Recv returns the cause.
			if err != nil && server.Context().Err() == nil {
				f.ins.L.Warn("failed to request an echo from a writer", zap.Error(err))
			}
		},
		Uptime:   xtime.Uptime,
		After:    time.After,
		MinDelay: time.Second,
		MaxHold:  2 * time.Second,
		MaxHeld:  4096,
	})
	s.receiver = receiver
	return s, err
}

// Recv returns the next request that is not an echo.
func (s *writerStream) Recv() (*WriterRequest, error) {
	if s.answersEchoes {
		req, sent, err := s.receiver.Receive()
		if err != nil {
			return nil, err
		}
		req.Sent = int64(sent)
		return req, nil
	}
	req, err := s.FrameWriterService_ExecServer.Recv()
	if err != nil {
		return nil, err
	}
	s.answersEchoes = req.GetConfig().GetAnswersEchoes()
	if req.Sent != 0 {
		req.Sent = int64(xtime.Uptime())
	}
	return req, nil
}

func (s *writerStream) Send(res *WriterResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.FrameWriterService_ExecServer.Send(res)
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

type streamerServer struct {
	*frameStreamerServerCore
	ins alamos.Instrumentation
}

func (f *streamerServer) Exec(server FrameStreamerService_ExecServer) error {
	return f.Handler(
		server.Context(),
		&streamerStream{FrameStreamerService_ExecServer: server, ins: f.ins},
	)
}

// streamerStream is the stream of a streamer. It answers the echo requests of the
// client.
type streamerStream struct {
	FrameStreamerService_ExecServer
	ins alamos.Instrumentation
	// mu guards Send and opened, since an echo goes out beside the responses.
	mu sync.Mutex
	// opened is true once the first response went out.
	opened bool
}

// Recv returns the next request that is not an echo request.
func (s *streamerStream) Recv() (*StreamerRequest, error) {
	for {
		req, err := s.FrameStreamerService_ExecServer.Recv()
		if err != nil || !req.EchoRequested {
			return req, err
		}
		// The end of the stream ends its context, and Recv returns the cause.
		if err = s.echo(); err != nil && s.Context().Err() == nil {
			s.ins.L.Warn("failed to send an echo to a streamer", zap.Error(err))
		}
	}
}

func (s *streamerStream) echo() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.FrameStreamerService_ExecServer.Send(
		&StreamerResponse{Echo: true, Sent: int64(xtime.Uptime())},
	)
}

func (s *streamerStream) Send(res *StreamerResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opened {
		s.opened = true
		res.AnswersEchoes = true
		// The first response shows the client the usual delay of the link.
		if res.Sent == 0 && res.Frame == nil && len(res.Buffer) == 0 {
			res.Sent = int64(xtime.Uptime())
		}
	}
	return s.FrameStreamerService_ExecServer.Send(res)
}

func (f *streamerServer) BindTo(reg grpc.ServiceRegistrar) {
	RegisterFrameStreamerServiceServer(reg, f)
}

func New(
	t *api.Transport,
	channelResolver codec.ChannelResolver,
	errs *errors.Codec,
	ins alamos.Instrumentation,
) fgrpc.BindableTransport {
	var (
		ws = &writerServer{
			ins: ins,
			framerWriterServerCore: &framerWriterServerCore{
				CreateTranslators: func() (
					fgrpc.BackwardTranslator[framer.WriterRequest, *WriterRequest],
					fgrpc.ForwardTranslator[framer.WriterResponse, *WriterResponse],
				) {
					codec := codec.NewDynamic(channelResolver)
					return frameWriterRequestTranslator{codec: codec},
						frameWriterResponseTranslator{}
				},
				ServiceDesc: &FrameWriterService_ServiceDesc,
				Errors:      errs,
			},
		}
		is = &iteratorServer{
			frameIteratorServerCore: &frameIteratorServerCore{
				CreateTranslators: func() (
					fgrpc.BackwardTranslator[framer.IteratorRequest, *IteratorRequest],
					fgrpc.ForwardTranslator[framer.IteratorResponse, *IteratorResponse],
				) {
					codec := codec.NewDynamic(channelResolver)
					return frameIteratorRequestTranslator{codec: codec},
						frameIteratorResponseTranslator{codec: codec, errs: errs}
				},
				ServiceDesc: &FrameIteratorService_ServiceDesc,
				Errors:      errs,
			},
		}
		ss = &streamerServer{
			ins: ins,
			frameStreamerServerCore: &frameStreamerServerCore{
				CreateTranslators: func() (
					fgrpc.BackwardTranslator[framer.StreamerRequest, *StreamerRequest],
					fgrpc.ForwardTranslator[framer.StreamerResponse, *StreamerResponse],
				) {
					codec := codec.NewDynamic(channelResolver)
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
	)
	t.FrameStreamer = ss
	t.FrameWriter = ws
	t.FrameIterator = is
	return fgrpc.CompoundBindableTransport{ws, is, ss}
}
