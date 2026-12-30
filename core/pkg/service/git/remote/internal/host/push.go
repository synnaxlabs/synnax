// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host

import (
	"context"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/synnaxlabs/x/errors"
)

const (
	// unpacked is the status of a pack that the host stored.
	unpacked = "ok"
	// moved is the status of a branch that the host moved.
	moved = "ok"
	// maxWords bounds how much of what the host says about a push is kept.
	maxWords = 4096
)

// receiver is the push half of the Git protocol over one transport.
type receiver interface {
	AdvertisedReferencesContext(ctx context.Context) (*packp.AdvRefs, error)
	// receivePack sends the request that write writes, once, and then calls read with
	// the start of the answer of the host, up to maxAnswer bytes.
	receivePack(
		ctx context.Context,
		write func(io.Writer) error,
		read func(io.Reader) error,
	) error
	io.Closer
}

// PushSession is a connection for one push to one repository. It ends with the context
// that opened it, and is not safe for concurrent use.
type PushSession struct {
	receiver receiver
	refs     *packp.AdvRefs
}

// newPushSession reads the branches of the repository that r connects to, and what the
// host can do. It closes r when that fails.
func newPushSession(ctx context.Context, r receiver) (*PushSession, error) {
	refs, err := r.AdvertisedReferencesContext(ctx)
	if err != nil {
		return nil, errors.Combine(explain(ctx, err), r.Close())
	}
	return &PushSession{receiver: r, refs: refs}, nil
}

// Head returns the hash of the commit at the head of branch, or "" when the repository
// has no such branch.
func (s *PushSession) Head(branch string) string {
	hash, ok := s.refs.References[plumbing.NewBranchReferenceName(branch).String()]
	if !ok {
		return ""
	}
	return hash.String()
}

// Move asks the host to move a branch.
type Move struct {
	// Branch is the name of the branch.
	Branch string
	// From is the commit that the branch must hold now. Empty for a new branch.
	From string
	// To is the commit that the branch then holds.
	To string
	// Pack writes a Git pack with To and each object that it reaches and that the host
	// lacks.
	Pack func(io.Writer) error
}

// Answer is what the host did with a Move.
type Answer struct {
	// Moved reports whether the branch holds the new commit.
	Moved bool
	// Status is why the host did not move the branch, in its own words.
	Status string
	// Words is what the host says beside that, on one line. Empty for most hosts.
	Words string
}

// Push sends the commits of m and asks the host to move the branch. A host that refuses
// to move it, because a rule protects the branch or because it moved, gives an Answer
// and no error. Call Push once.
func (s *PushSession) Push(ctx context.Context, m Move) (Answer, error) {
	req, err := s.request(m)
	if err != nil {
		return Answer{}, err
	}
	var a Answer
	if err = s.receiver.receivePack(ctx, func(w io.Writer) error {
		if err := req.Encode(w); err != nil {
			return err
		}
		return m.Pack(w)
	}, func(r io.Reader) (err error) {
		a, err = readAnswer(r, req)
		return err
	}); err != nil {
		return Answer{}, explain(ctx, err)
	}
	return a, nil
}

// request returns what m asks, for a host that says what it does with a push.
func (s *PushSession) request(m Move) (*packp.ReferenceUpdateRequest, error) {
	req := packp.NewReferenceUpdateRequestFromCapabilities(s.refs.Capabilities)
	if !req.Capabilities.Supports(capability.ReportStatus) {
		return nil, errors.New("the host does not say what it does with a push")
	}
	req.Commands = []*packp.Command{{
		Name: plumbing.NewBranchReferenceName(m.Branch),
		Old:  plumbing.NewHash(m.From),
		New:  plumbing.NewHash(m.To),
	}}
	// Quiet leaves out the progress of the host, but not what its rules say.
	for _, c := range []capability.Capability{
		capability.Quiet, capability.Sideband64k,
	} {
		if s.refs.Capabilities.Supports(c) {
			if err := req.Capabilities.Set(c); err != nil {
				return nil, err
			}
		}
	}
	return req, nil
}

// readAnswer reads what the host did with the one command of req.
func readAnswer(r io.Reader, req *packp.ReferenceUpdateRequest) (Answer, error) {
	var said words
	if req.Capabilities.Supports(capability.Sideband64k) {
		d := sideband.NewDemuxer(sideband.Sideband64k, r)
		d.Progress = &said
		r = d
	}
	report := packp.NewReportStatus()
	if err := report.Decode(r); err != nil {
		return Answer{}, errors.Wrap(err, "read what the host did with the push")
	}
	said.drain(r)
	if report.UnpackStatus != unpacked {
		return Answer{}, errors.Newf(
			"the host did not store the commits: %s", report.UnpackStatus,
		)
	}
	name := req.Commands[0].Name
	i := slices.IndexFunc(report.CommandStatuses, func(s *packp.CommandStatus) bool {
		return s.ReferenceName == name
	})
	if i < 0 {
		return Answer{}, errors.Newf(
			"the host did not say if it moved %q", name.Short(),
		)
	}
	a := Answer{Words: said.String(), Status: report.CommandStatuses[i].Status}
	if a.Moved = a.Status == moved; a.Moved {
		a.Status = ""
	}
	return a, nil
}

// Close closes the session.
func (s *PushSession) Close() error { return s.receiver.Close() }

// words keeps the start of what a host says beside its report.
type words struct{ text strings.Builder }

// Write implements io.Writer.
func (w *words) Write(b []byte) (int, error) {
	w.text.Write(b[:min(len(b), maxWords-w.text.Len())])
	return len(b), nil
}

// drain reads r to its end, for what a host says after its report, such as the address
// of the page that opens a pull request. A connection that fails here loses only that.
func (w *words) drain(r io.Reader) {
	for b := make([]byte, 512); ; {
		if _, err := r.Read(b); err != nil {
			return
		}
	}
}

// String returns the words on one line, without the bytes that control a terminal.
func (w *words) String() string {
	printable := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsPrint(r):
			return r
		default:
			return -1
		}
	}, strings.ToValidUTF8(w.text.String(), ""))
	return strings.Join(strings.Fields(printable), " ")
}
