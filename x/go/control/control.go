// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package control defines control authority: the subjects, authority levels, states,
// and transfers that decide who controls a resource. The Core's framer uses it to
// decide which writer controls a channel.
package control

import (
	"fmt"

	"github.com/synnaxlabs/x/override"
	"go.uber.org/zap"
)

// Override implements config.Config, setting any zero-valued fields on s to the
// corresponding values from other.
func (s Subject) Override(other Subject) Subject {
	s.Name = override.String(s.Name, other.Name)
	s.Key = override.String(s.Key, other.Key)
	s.Group = override.Numeric(s.Group, other.Group)
	s.Source = override.Nil(s.Source, other.Source)
	s.Owner = override.Nil(s.Owner, other.Owner)
	return s
}

// String implements fmt.Stringer to nicely print out information about the subject.
func (s Subject) String() string {
	if s.Name != "" {
		return fmt.Sprintf("[%s]<%s>", s.Name, s.Key)
	}
	return fmt.Sprintf("<%s>", s.Key)
}

// String implements fmt.Stringer to print out a nice representation of the control
// state.
func (s State[R]) String() string {
	return fmt.Sprintf(
		"%s with authority %v over %v",
		s.Subject,
		s.Authority,
		s.Resource,
	)
}

func (t Transfer[R]) assertValid() {
	if t.From == nil || t.To == nil {
		return
	}
	if t.From.Resource != t.To.Resource {
		zap.S().
			DPanicf("transfer must have the same resource in its to and from field. received %s and %s", t.From.Resource, t.To.Resource)
	}
}

// Occurred returns true when exactly one of From and To is nil, or when they differ in
// the key of the subject or in authority.
func (t Transfer[R]) Occurred() bool {
	t.assertValid()
	if t.From != nil && t.To != nil {
		return t.From.Subject.Key != t.To.Subject.Key ||
			t.From.Authority != t.To.Authority
	}
	return t.From != nil || t.To != nil
}

// IsRelease returns true if the transfer is a release to an uncontrolled state.
func (t Transfer[R]) IsRelease() bool {
	t.assertValid()
	return t.Occurred() && t.To == nil
}

// IsAcquire returns true if the transfer is an acquisition from an uncontrolled state.
func (t Transfer[R]) IsAcquire() bool {
	t.assertValid()
	return t.Occurred() && t.From == nil
}

// String implements fmt.Stringer to return a nicely formatted string representation of
// the control transfer.
func (t Transfer[R]) String() string {
	t.assertValid()
	if !t.Occurred() {
		return "no transfer occurred"
	}
	if t.IsAcquire() {
		return fmt.Sprintf(
			"%s(%v) acquired %v",
			t.To.Subject,
			t.To.Authority,
			t.To.Resource,
		)
	}
	if t.IsRelease() {
		return fmt.Sprintf(
			"%s(%v) released %v",
			t.From.Subject,
			t.From.Authority,
			t.From.Resource,
		)
	}
	return fmt.Sprintf("transfer over %v from %s(%v) to %s(%v)",
		t.From.Resource,
		t.From.Subject,
		t.From.Authority,
		t.To.Subject,
		t.To.Authority,
	)
}
