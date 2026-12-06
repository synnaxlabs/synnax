// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"
	"slices"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// recordSender sends a stream's responses without the samples of record channels that
// its subject cannot read.
type recordSender struct {
	freighter.StreamSender[StreamerResponse]
	ctx     context.Context
	subject resource.ID
	service *Service
	// held holds each policy that the subject's roles held at a check since the stream
	// opened.
	held set.Set[resource.ID]
	// policies are the policies of the subject's roles at the last check.
	policies []policy.Policy
	// missedRequested sets whether a change of access sends a missed marker.
	missedRequested bool
	// applied is the Applied of the responses that Send dropped, which the next
	// response it sends carries.
	applied int
}

func (s *Service) newRecordSender(
	ctx context.Context,
	subject resource.ID,
	missedRequested bool,
	sender freighter.StreamSender[StreamerResponse],
) (*recordSender, error) {
	r := &recordSender{
		StreamSender:    sender,
		ctx:             ctx,
		subject:         subject,
		service:         s,
		held:            make(set.Set[resource.ID]),
		missedRequested: missedRequested,
	}
	if _, _, err := r.allowed(); err != nil {
		return nil, err
	}
	return r, nil
}

// Send implements freighter.StreamSender. It reads the policies of the subject again
// for each frame that holds record samples, so a policy change applies from the next
// such frame. The delete of a policy that the subject's roles held at any such check is
// also sent, because the delete removes what let the subject read it. A frame left with
// no samples is not sent, and the next response that Send sends carries its Applied.
// When the policies grant other access than at the last check, Send then sends a missed
// marker to a stream that asked for one, since the stream did not carry the changes to
// records that the subject could not read. Send also drops each sample whose check is
// gone because the stream lags, and then sends a missed marker in the same way.
func (s *recordSender) Send(res StreamerResponse) error {
	if !s.carriesRecords(res.Frame) {
		return s.send(res)
	}
	allowed, changed, err := s.allowed()
	if err != nil {
		return err
	}
	deleted := func(id resource.ID) bool { return allowed(id) || s.held.Contains(id) }
	var (
		keys   channel.Keys
		series []telem.Series
		gone   bool
	)
	for key, sr := range res.Frame.Entries() {
		if record, ok := s.service.records[key]; ok {
			keep := allowed
			if record.Deleted {
				keep = deleted
			}
			var lost bool
			if sr, lost, err = keepAllowed(sr, record, keep); err != nil {
				return err
			}
			gone = gone || lost
			if sr.Size() == 0 {
				continue
			}
		}
		keys = append(keys, key)
		series = append(series, sr)
	}
	res.Frame = frame.NewMulti(keys, series)
	if res.Frame.Empty() {
		s.carry(res)
	} else if err = s.send(res); err != nil {
		return err
	}
	if (!changed && !gone) || !s.missedRequested {
		return nil
	}
	return s.send(StreamerResponse{Missed: true, MissedRanges: s.missedRanges()})
}

// missedRanges maps each record channel to the zero range, because a change of access
// or a gone check can hide a change on any of them, and record channels store no
// samples.
func (s *recordSender) missedRanges() map[channel.Key]telem.TimeRange {
	ranges := make(map[channel.Key]telem.TimeRange, len(s.service.records))
	for key := range s.service.records {
		ranges[key] = telem.TimeRange{}
	}
	return ranges
}

// carry drops res, and the next response that send sends carries its Applied.
func (s *recordSender) carry(res StreamerResponse) { s.applied += res.Applied }

// send sends res with the Applied of the responses that Send dropped before it.
func (s *recordSender) send(res StreamerResponse) error {
	res.Applied += s.applied
	s.applied = 0
	return s.StreamSender.Send(res)
}

// referenceResponse returns a frame of key with the target of each change that the
// subject can retrieve along with one of the holders that changed it, and false when it
// would hold none. It leaves held alone, so it can run beside Send.
func (s *recordSender) referenceResponse(
	key channel.Key,
	changes []signals.ReferenceChange,
) (StreamerResponse, bool, error) {
	policies, err := s.currentPolicies()
	if err != nil {
		return StreamerResponse{}, false, err
	}
	allowed := rbac.Allows(s.subject, policies, access.ActionRetrieve)
	var data []byte
	for _, c := range changes {
		if allowed(c.Target) && slices.ContainsFunc(c.Holders, allowed) {
			sample := telem.MarshalVariableSample([]byte(c.Target.String()))
			data = append(data, sample...)
		}
	}
	if len(data) == 0 {
		return StreamerResponse{}, false, nil
	}
	series := telem.Series{DataType: telem.StringT, Data: data}
	return StreamerResponse{
		Frame: frame.NewMulti(channel.Keys{key}, []telem.Series{series}),
	}, true, nil
}

// allowed returns the check of the subject's current policies, adds them to held, and
// returns whether they grant other access than the policies of the last check.
func (s *recordSender) allowed() (func(resource.ID) bool, bool, error) {
	policies, err := s.currentPolicies()
	if err != nil {
		return nil, false, err
	}
	// The policies come in no fixed order, and SameAccess compares them in order.
	slices.SortFunc(policies, func(a, b policy.Policy) int {
		return a.Key.Compare(b.Key)
	})
	for _, p := range policies {
		s.held.Add(p.ResourceID())
	}
	changed := !rbac.SameAccess(s.policies, policies)
	s.policies = policies
	return rbac.Allows(s.subject, policies, access.ActionRetrieve), changed, nil
}

func (s *recordSender) carriesRecords(fr Frame) bool {
	for key := range fr.Keys() {
		if _, ok := s.service.records[key]; ok {
			return true
		}
	}
	return false
}

// currentPolicies returns the current policies of the subject.
func (s *recordSender) currentPolicies() ([]policy.Policy, error) {
	var policies []policy.Policy
	err := s.service.db.WithSnapshot(s.ctx, func(snap gorp.Snapshot) (err error) {
		policies, err = s.service.access.NewEnforcer(snap).Policies(s.ctx, s.subject)
		return err
	})
	return policies, err
}

// admits returns whether a subject that allowed admits may receive sample, a sample of
// the channel of record: by the check of record when it has one, and else by the record
// of the sample. It also returns whether the check of sample is gone, which admits
// none.
func admits(
	record signals.Record,
	allowed func(resource.ID) bool,
	sample []byte,
) (admitted, gone bool, err error) {
	if record.Check != nil {
		check, found := record.Check(sample)
		if !found {
			return false, true, nil
		}
		// A batch with no check of its own goes by its resource.
		if check != nil {
			return check(allowed), false, nil
		}
	}
	id, err := record.Of(sample)
	if err != nil {
		return false, false, err
	}
	return allowed(id), false, nil
}

// keepAllowed returns a copy of the series with only the samples that a subject that
// allowed admits may receive, and whether it dropped a sample whose check is gone.
// Streams share the series they receive, so it never changes them.
func keepAllowed(
	series telem.Series,
	record signals.Record,
	allowed func(resource.ID) bool,
) (telem.Series, bool, error) {
	kept := telem.Series{
		TimeRange:         series.TimeRange,
		DataType:          series.DataType,
		Alignment:         series.Alignment,
		AlignmentMultiple: series.AlignmentMultiple,
		Clock:             series.Clock,
	}
	variable := series.DataType.IsVariable()
	anyGone := false
	for sample := range series.Samples() {
		ok, gone, err := admits(record, allowed, sample)
		if err != nil {
			return telem.Series{}, false, err
		}
		anyGone = anyGone || gone
		if !ok {
			continue
		}
		if variable {
			sample = telem.MarshalVariableSample(sample)
		}
		kept.Data = append(kept.Data, sample...)
	}
	return kept, anyGone, nil
}
