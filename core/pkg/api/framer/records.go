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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// recordFilter passes a stream's responses without the samples of record channels that
// its subject cannot read.
type recordFilter struct {
	confluence.AbstractLinear[StreamerResponse, StreamerResponse]
	subject access.Subject
	service *Service
	// held holds each policy of the subject's role that the subject could retrieve at a
	// check since the stream opened.
	held set.Set[resource.ID]
	// policies are the policies of the subject's role at the last check.
	policies []policy.Policy
	// missedRequested sets whether a change of access sends a missed marker.
	missedRequested bool
}

func (s *Service) newRecordFilter(
	ctx context.Context,
	subject access.Subject,
	missedRequested bool,
) (*recordFilter, error) {
	r := &recordFilter{
		subject:         subject,
		service:         s,
		held:            make(set.Set[resource.ID]),
		missedRequested: missedRequested,
	}
	if _, _, err := r.allowed(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Flow implements confluence.Flow.
func (s *recordFilter) Flow(ctx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	s.GoRange(ctx, s.filter, o.Signal...)
}

// filter passes res on. It reads the policies of the subject again for each frame that
// holds record samples, so a policy change applies from the next such frame. The delete
// of a policy of its role that the subject could retrieve at any such check is also
// sent, because the delete removes what let the subject read it. A frame left with no
// samples is not sent. When the policies grant other access than at the last check,
// filter then passes a missed marker to a stream that asked for one, since the stream
// did not carry the changes to records that the subject could not read. filter also
// drops each sample whose check is gone because the stream lags, and then passes a
// missed marker in the same way.
func (s *recordFilter) filter(ctx context.Context, res StreamerResponse) error {
	if !s.carriesRecords(res.Frame) {
		return signal.SendUnderContext(ctx, s.Out.Inlet(), res)
	}
	allowed, changed, err := s.allowed(ctx)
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
		if record, ok := s.service.cfg.Records[key]; ok {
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
	if !res.Frame.Empty() {
		if err = signal.SendUnderContext(ctx, s.Out.Inlet(), res); err != nil {
			return err
		}
	}
	if (!changed && !gone) || !s.missedRequested {
		return nil
	}
	return signal.SendUnderContext(
		ctx,
		s.Out.Inlet(),
		StreamerResponse{Missed: true, MissedRanges: s.missedRanges()},
	)
}

// missedRanges maps each record channel to the zero range, because a change of access
// or a gone check can hide a change on any of them, and record channels store no
// samples.
func (s *recordFilter) missedRanges() map[channel.Key]telem.TimeRange {
	ranges := make(map[channel.Key]telem.TimeRange, len(s.service.cfg.Records))
	for key := range s.service.cfg.Records {
		ranges[key] = telem.TimeRange{}
	}
	return ranges
}

// allowed returns the check of the subject's current policies, which also admits the
// records of ServiceConfig.Shipped. It adds the policies to held, and returns whether
// they grant other access than the policies of the last check.
func (s *recordFilter) allowed(
	ctx context.Context,
) (func(resource.ID) bool, bool, error) {
	var policies []policy.Policy
	if err := s.service.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		policies, err = s.service.cfg.RBAC.NewEnforcer(snap).Policies(ctx, s.subject)
		return err
	}); err != nil {
		return nil, false, err
	}
	// The policies come in no fixed order, and SameAccess compares them in order. A
	// scope can split a policy into several with one key, which must keep their order.
	slices.SortStableFunc(policies, func(a, b policy.Policy) int {
		return a.Key.Compare(b.Key)
	})
	allowed := rbac.Allows(s.subject, policies, access.ActionRetrieve)
	for _, p := range policies {
		if id := p.ResourceID(); allowed(id) {
			s.held.Add(id)
		}
	}
	changed := !rbac.SameAccess(s.policies, policies)
	s.policies = policies
	return func(id resource.ID) bool {
		return allowed(id) || slices.Contains(s.service.cfg.Shipped, id)
	}, changed, nil
}

func (s *recordFilter) carriesRecords(fr Frame) bool {
	for key := range fr.Keys() {
		if _, ok := s.service.cfg.Records[key]; ok {
			return true
		}
	}
	return false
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
		Unit:              series.Unit,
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
