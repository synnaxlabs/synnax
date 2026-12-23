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
	iter *cesium.Iterator
	// err is the error of the last failed read. The storage reads nothing more while
	// it holds one, and a seek or SetBounds clears it.
	err error
	// seqNum is the sequence number of the next request.
	seqNum int
}

func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
) (confluence.Segment[Request, Response], error) {
	timed, err := s.timedOf(ctx, cfg)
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
	return &storage{iter: iter}, nil
}

// Flow implements confluence.Segment.
func (s *storage) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	sCtx.Go(func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return errors.Combine(s.close(), ctx.Err())
			case req, ok := <-s.In.Outlet():
				if !ok {
					return s.close()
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
					return errors.Combine(s.close(), sendErr)
				}
			}
		}
	}, o.Signal...)
}

func (s *storage) close() error { return errors.Combine(s.err, s.iter.Close()) }

func (s *storage) exec(ctx context.Context, req Request, seqNum int) (bool, error) {
	var sendErr error
	emit := func(fr cesium.Frame) error {
		sendErr = signal.SendUnderContext(ctx, s.Out.Inlet(), Response{
			Variant: ResponseVariantData,
			// The wire labels the data of a Prev as CommandNext too.
			Command: CommandNext,
			SeqNum:  seqNum,
			Frame:   frame.NewFromStorage(fr),
		})
		return sendErr
	}
	// read keeps the error of a failed read, which the chunked reads of the storage
	// iterator do not keep. A failed send is not a failed read.
	read := func(ok bool, err error) (bool, error) {
		if err != nil && sendErr == nil {
			s.err = err
		}
		return ok, err
	}
	switch req.Command {
	case CommandNext:
		if s.err != nil {
			return false, s.err
		}
		return read(s.iter.NextChunks(ctx, req.Span, emit))
	case CommandPrev:
		if s.err != nil {
			return false, s.err
		}
		return read(s.iter.PrevChunks(ctx, req.Span, emit))
	case CommandSeekFirst:
		s.err = nil
		return s.iter.SeekFirst(ctx), nil
	case CommandSeekLast:
		s.err = nil
		return s.iter.SeekLast(ctx), nil
	case CommandSeekLE:
		s.err = nil
		return s.iter.SeekLE(ctx, req.Stamp), nil
	case CommandSeekGE:
		s.err = nil
		return s.iter.SeekGE(ctx, req.Stamp), nil
	case CommandSeekKeyframe:
		s.err = nil
		return s.iter.SeekKeyframe(ctx, req.Stamp), nil
	case CommandValid:
		return s.iter.Valid(), nil
	case CommandError:
		return false, errors.Combine(s.err, s.iter.Error())
	case CommandSetBounds:
		s.err = nil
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

// timedOf returns each key of cfg outside cfg.UntimedKeys that no index of cfg.Keys
// times, so each frame of the read holds the stamps of its series. A channel with no
// index takes the stamps of the clock of each of its segments.
func (s *Service) timedOf(ctx context.Context, cfg Config) (channel.Keys, error) {
	rp := s.resolver.Load()
	if rp == nil || *rp == nil {
		return nil, errors.New(
			"cannot open an iterator: no channel resolver configured",
		)
	}
	var (
		timed   channel.Keys
		read    = set.New(cfg.Keys...)
		untimed = set.New(cfg.UntimedKeys...)
		lookup  = make(channel.Keys, 0, len(cfg.Keys))
	)
	for _, key := range cfg.Keys {
		if !untimed.Contains(key) {
			lookup = append(lookup, key)
		}
	}
	if len(lookup) == 0 {
		return nil, nil
	}
	records, err := (*rp).Resolve(ctx, lookup)
	if err != nil {
		return nil, err
	}
	for _, key := range lookup {
		ch, ok := records[key]
		// Storage holds no data of a virtual channel.
		if !ok || ch.Virtual {
			return nil, channel.Error{Key: key, Err: cesium.ErrChannelNotFound}
		}
		if index := ch.Index(); index != 0 && read.Contains(index) {
			continue
		}
		timed = append(timed, key)
	}
	return timed, nil
}
