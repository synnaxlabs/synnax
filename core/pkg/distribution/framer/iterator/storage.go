// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
)

func translateResponse(
	_ context.Context,
	res cesium.IteratorResponse,
) (Response, bool, error) {
	return Response{
		Ack:     res.Ack,
		Variant: ResponseVariant(res.Variant),
		SeqNum:  res.SeqNum,
		Error:   res.Err,
		Command: Command(res.Command),
		Frame:   frame.NewFromStorage(res.Frame),
	}, true, nil
}

func newStorageRequestTranslator() func(
	ctx context.Context,
	in Request,
) (cesium.IteratorRequest, bool, error) {
	seqNum := 0
	return func(ctx context.Context, req Request) (cesium.IteratorRequest, bool, error) {
		oReq := cesium.IteratorRequest{
			Command: cesium.IteratorCommand(req.Command),
			Span:    req.Span,
			Stamp:   req.Stamp,
			Bounds:  req.Bounds,
			SeqNum:  seqNum,
		}
		seqNum++
		return oReq, true, nil
	}
}

func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
) (confluence.Segment[Request, Response], error) {
	clocks, err := s.clocksOf(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var st *stamper
	if len(clocks) > 0 {
		if st, err = newStamper(s.cfg.TS, cfg, clocks); err != nil {
			return nil, err
		}
	}
	iter, err := s.cfg.TS.NewStreamIterator(cesium.IteratorConfig{
		Bounds:        cfg.Bounds,
		Channels:      channel.Keys(lo.Without(cfg.Keys, clocks...)).Uint32(),
		AutoChunkSize: cfg.ChunkSize,
		Reduction:     cfg.Reduction,
	})
	if err != nil {
		if st != nil {
			err = errors.Combine(err, st.reader.Close())
		}
		return nil, err
	}
	pipe := plumber.New()
	reqT := &confluence.LinearTransform[Request, cesium.IteratorRequest]{}
	reqT.Transform = newStorageRequestTranslator()
	resT := &confluence.LinearTransform[cesium.IteratorResponse, Response]{}
	resT.Transform = translateResponse
	pipe.SetSegment[cesium.IteratorRequest, cesium.IteratorResponse]("storage", iter)
	pipe.SetSegment[Request, cesium.IteratorRequest]("requests", reqT)
	pipe.SetSegment[cesium.IteratorResponse, Response]("responses", resT)
	pipe.MustConnect[cesium.IteratorRequest]("requests", "storage", 1)
	pipe.MustConnect[cesium.IteratorResponse]("storage", "responses", 1)
	seg := &plumber.Segment[Request, Response]{Pipeline: pipe}
	lo.Must0(seg.RouteInletTo("requests"))
	if st == nil {
		lo.Must0(seg.RouteOutletFrom("responses"))
		return seg, nil
	}
	pipe.SetSegment[Response, Response]("time", st)
	pipe.MustConnect[Response]("responses", "time", 1)
	lo.Must0(seg.RouteOutletFrom("time"))
	return seg, nil
}

// clocksOf returns the index of each key of cfg outside cfg.UntimedKeys that an index
// other than itself times.
func (s *Service) clocksOf(ctx context.Context, cfg Config) (channel.Keys, error) {
	var clocks channel.Keys
	for _, key := range cfg.Keys {
		if cfg.UntimedKeys.Contains(key) {
			continue
		}
		ch, err := s.cfg.TS.RetrieveChannel(ctx, uint32(key))
		if err != nil {
			return nil, err
		}
		if index := channel.Key(ch.Index); index != 0 && index != key {
			clocks = append(clocks, index)
		}
	}
	return lo.Uniq(clocks), nil
}
