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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// storage runs the requests of a stream on one storage iterator, in order. It answers
// each request with an acknowledgement, after one data response for each chunk that a
// Next or a Prev reads.
type storage struct {
	confluence.AbstractUnarySink[Request]
	confluence.AbstractUnarySource[Response]
	iter *cesium.Iterator
	// stamper is nil when no key of the read has a clock to read.
	stamper *stamper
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
	clocks, unreduced, err := s.clocksOf(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var st *stamper
	if len(clocks) > 0 {
		if st, err = newStamper(s.cfg.TS, cfg, clocks, unreduced); err != nil {
			return nil, err
		}
	}
	iter, err := s.cfg.TS.OpenIterator(cesium.IteratorConfig{
		Bounds:        cfg.Bounds,
		Channels:      cfg.Keys.Uint32(),
		AutoChunkSize: cfg.ChunkSize,
		Reduction:     cfg.Reduction,
	})
	if err != nil {
		if st != nil {
			err = errors.Combine(err, st.close())
		}
		return nil, err
	}
	return &storage{iter: iter, stamper: st}, nil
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

func (s *storage) close() error {
	err := errors.Combine(s.err, s.iter.Close())
	if s.stamper != nil {
		err = errors.Combine(err, s.stamper.close())
	}
	return err
}

// clearErr clears the kept error and the errors of the stamper's readers, as a seek
// clears the error of the storage iterator.
func (s *storage) clearErr() {
	s.err = nil
	if s.stamper != nil {
		s.stamper.clearErrors()
	}
}

func (s *storage) exec(ctx context.Context, req Request, seqNum int) (bool, error) {
	var sendErr error
	emit := func(fr cesium.Frame) error {
		out := frame.NewFromStorage(fr)
		if s.stamper != nil {
			var err error
			if out, err = s.stamper.time(ctx, out); err != nil {
				return err
			}
		}
		sendErr = signal.SendUnderContext(ctx, s.Out.Inlet(), Response{
			Variant: ResponseVariantData,
			// The wire labels the data of a Prev as CommandNext too.
			Command: CommandNext,
			SeqNum:  seqNum,
			Frame:   out,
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
		s.clearErr()
		return s.iter.SeekFirst(), nil
	case CommandSeekLast:
		s.clearErr()
		return s.iter.SeekLast(), nil
	case CommandSeekLE:
		s.clearErr()
		return s.iter.SeekLE(req.Stamp), nil
	case CommandSeekGE:
		s.clearErr()
		return s.iter.SeekGE(req.Stamp), nil
	case CommandValid:
		return s.iter.Valid(), nil
	case CommandError:
		return false, errors.Combine(s.err, s.iter.Error())
	case CommandSetBounds:
		s.err = nil
		s.iter.SetBounds(req.Bounds)
		if s.stamper != nil {
			s.stamper.setBounds(req.Bounds)
		}
		return true, nil
	default:
		return false, errors.Wrapf(
			validate.ErrValidation,
			"invalid iterator command %d",
			req.Command,
		)
	}
}

// clocksOf returns the index of each key of cfg outside cfg.UntimedKeys that an index
// outside cfg.Keys times. It also maps each such key whose samples the read's limit
// leaves unreduced to its index.
func (s *Service) clocksOf(
	ctx context.Context,
	cfg Config,
) (channel.Keys, map[channel.Key]channel.Key, error) {
	_, limited := cfg.Reduction.Variant.(telem.LimitReduction)
	var (
		clocks    channel.Keys
		unreduced map[channel.Key]channel.Key
	)
	for _, key := range cfg.Keys {
		if cfg.UntimedKeys.Contains(key) {
			continue
		}
		ch, err := s.cfg.TS.RetrieveChannel(ctx, uint32(key))
		if err != nil {
			return nil, nil, err
		}
		index := channel.Key(ch.Index)
		if index == 0 || cfg.Keys.Contains(index) {
			continue
		}
		clocks = append(clocks, index)
		if limited && !telem.Reducible(ch.DataType) {
			if unreduced == nil {
				unreduced = make(map[channel.Key]channel.Key)
			}
			unreduced[key] = index
		}
	}
	return lo.Uniq(clocks), unreduced, nil
}
