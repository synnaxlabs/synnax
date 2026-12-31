// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"io"
	"uuid"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
)

// Local returns a Stream of a Config that leads to a writer of this Core in svc. With
// it, a Writer brings samples of another Core here. Copies then holds the channel here
// of each channel there. The Mode of the Config must store each sample or fail, as
// framer.WriterModePersistOnly does, since the Stream does not tell of a full disk.
func Local(svc *framer.Service) func(
	context.Context, string, http.Codec,
) (freighter.ClientStream[Request, Response], error) {
	return func(
		ctx context.Context, _ string, _ http.Codec,
	) (freighter.ClientStream[Request, Response], error) {
		return &localStream{
			open: func(cfg framer.WriterConfig) (*framer.Writer, error) {
				return svc.OpenWriter(ctx, cfg)
			},
			// A Writer leaves at most maxOpen requests with no answer, and opens and
			// closes the stream once.
			answers: make(chan Response, maxOpen+1),
		}, nil
	}
}

// localStream answers each request in Send. It is not safe for concurrent Sends.
type localStream struct {
	open   func(framer.WriterConfig) (*framer.Writer, error)
	writer *framer.Writer
	// answers closes with the stream. ended then holds what ended it.
	answers chan Response
	ended   error
}

// Send implements freighter.ClientStream.
func (s *localStream) Send(req Request) error {
	if s.ended != nil {
		return io.EOF
	}
	if err := s.exec(req); err != nil {
		s.end(err)
		return io.EOF
	}
	return nil
}

func (s *localStream) exec(req Request) (err error) {
	res := Response{Command: req.Command, Authorized: true}
	switch req.Command {
	case framer.WriterCommandOpen:
		cfg := framer.WriterConfig{
			ControlSubject: control.Subject{
				Key: uuid.New().String(), Name: req.Config.ControlSubject.Name,
			},
			Keys:             req.Config.Keys,
			TimeGroups:       req.Config.TimeGroups,
			DataTypes:        req.Config.DataTypes,
			UnitKeys:         req.Config.UnitKeys,
			Mode:             req.Config.Mode,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}
		if s.writer, err = s.open(cfg); err != nil {
			return err
		}
		res.Clocks = cfg.GroupClocks(s.writer.Clocks())
	case framer.WriterCommandWrite:
		if _, err = s.writer.Write(req.frame); err != nil {
			return err
		}
		// The commit says what a write could not do.
		return nil
	case framer.WriterCommandCommit:
		if _, res.Authorized, err = s.writer.Commit(); err != nil {
			return err
		}
	case framer.WriterCommandEndDomain:
		if res.Authorized, err = s.writer.EndDomain(req.Config.Keys); err != nil {
			return err
		}
	case framer.WriterCommandSetAuthority:
		fallthrough
	default:
		return errors.Newf("a local writer does not know the command %s", req.Command)
	}
	s.answers <- res
	return nil
}

// Receive implements freighter.ClientStream.
func (s *localStream) Receive() (Response, error) {
	res, ok := <-s.answers
	if !ok {
		return Response{}, s.ended
	}
	return res, nil
}

// CloseSend implements freighter.ClientStream. It closes the writer.
func (s *localStream) CloseSend() error {
	if s.ended == nil {
		s.end(io.EOF)
	}
	return nil
}

// end closes the writer and ends the stream with err, or with the error of the close.
func (s *localStream) end(err error) {
	if s.writer != nil {
		err = errors.Combine(errors.Skip(err, io.EOF), s.writer.Close())
	}
	s.ended = err
	if s.ended == nil {
		s.ended = io.EOF
	}
	close(s.answers)
}
