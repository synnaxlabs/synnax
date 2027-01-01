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

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
)

// storage runs the requests of a stream on one storage iterator, in order. It answers
// each request with an acknowledgement, after one data response for each chunk that a
// Next or a Prev reads.
type storage struct {
	confluence.AbstractUnarySink[Request]
	confluence.AbstractUnarySource[Response]
	iter  *cesium.Iterator
	units *units.Reader
	// seqNum is the sequence number of the next request.
	seqNum int
}

func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
) (confluence.Segment[Request, Response], error) {
	reader, timed, err := s.open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	iter, err := s.cfg.TS.OpenIterator(cesium.IteratorConfig{
		Bounds:        cfg.Bounds,
		Channels:      cfg.Keys.Uint32(),
		AutoChunkSize: cfg.ChunkSize,
		Reduction:     cfg.Reduction,
		Timed:         timed.Uint32(),
	})
	if err != nil {
		return nil, err
	}
	return &storage{iter: iter, units: reader}, nil
}

// Flow implements confluence.Segment.
func (s *storage) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	// A deferral also runs after a read that panics.
	o.Signal = append(o.Signal, signal.DeferErr(s.iter.Close))
	sCtx.Go(s.serve, o.Signal...)
}

// Run implements confluence.Runner. It closes the storage iterator before its output.
func (s *storage) Run(ctx context.Context) (err error) {
	defer s.Out.Close()
	// serve fails only when ctx ends, so a failed close leads.
	defer func() { err = errors.Combine(s.iter.Close(), err) }()
	return s.serve(ctx)
}

func (s *storage) serve(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case req, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			seqNum := s.seqNum
			s.seqNum++
			ok, err := s.exec(ctx, req, seqNum)
			if sendErr := signal.SendUnderContext(ctx, s.Out.Inlet(), Response{
				Variant: ResponseVariantAck,
				Command: req.Command,
				SeqNum:  seqNum,
				Ack:     ok,
				Error:   err,
			}); sendErr != nil {
				return sendErr
			}
		}
	}
}

func (s *storage) exec(ctx context.Context, req Request, seqNum int) (bool, error) {
	emit := func(stored cesium.Frame) error {
		fr, err := s.units.Convert(ctx, frame.NewFromStorage(stored))
		if err != nil {
			return err
		}
		return signal.SendUnderContext(ctx, s.Out.Inlet(), Response{
			Variant: ResponseVariantData,
			// The wire labels the data of a Prev as CommandNext too.
			Command: CommandNext,
			SeqNum:  seqNum,
			Frame:   fr,
		})
	}
	switch req.Command {
	case CommandNext:
		return s.iter.NextChunks(ctx, req.Span, emit)
	case CommandPrev:
		return s.iter.PrevChunks(ctx, req.Span, emit)
	case CommandSeekFirst:
		return s.iter.SeekFirst(ctx), nil
	case CommandSeekLast:
		return s.iter.SeekLast(ctx), nil
	case CommandSeekLE:
		return s.iter.SeekLE(ctx, req.Stamp), nil
	case CommandSeekGE:
		return s.iter.SeekGE(ctx, req.Stamp), nil
	case CommandValid:
		return s.iter.Valid(), nil
	case CommandError:
		return false, s.iter.Error()
	case CommandSetBounds:
		s.iter.SetBounds(req.Bounds)
		return true, nil
	default:
		return false, errors.Wrapf(
			validate.ErrValidation,
			"invalid iterator command %d",
			req.Command,
		)
	}
}

// open returns the units.Reader of a read with cfg, and each key of cfg outside
// cfg.UntimedKeys, so each frame of the read holds the stamps of the series of the key.
func (s *Service) open(
	ctx context.Context,
	cfg Config,
) (*units.Reader, channel.Keys, error) {
	rp := s.resolver.Load()
	if rp == nil || *rp == nil {
		return nil, nil, errors.New(
			"cannot open an iterator: no channel resolver configured",
		)
	}
	records, err := (*rp).Resolve(ctx, cfg.Keys)
	if err != nil {
		return nil, nil, err
	}
	var (
		untimed = set.New(cfg.UntimedKeys...)
		timed   = make(channel.Keys, 0, len(cfg.Keys))
	)
	for _, key := range cfg.Keys {
		// A clock of an upgraded store can have no record.
		if untimed.Contains(key) {
			continue
		}
		ch, ok := records[key]
		// Storage holds no data of a virtual channel.
		if !ok || ch.Virtual {
			return nil, nil, channel.Error{Key: key, Err: cesium.ErrChannelNotFound}
		}
		timed = append(timed, key)
	}
	reader := units.NewReader(*rp)
	if err = reader.Set(cfg.Units, records); err != nil {
		return nil, nil, err
	}
	return reader, timed, nil
}
