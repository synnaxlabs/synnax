// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// requestsOf returns a request write for the start request and each request of each
// enabled entry of cfg, at entries.i.start_request and entries.i.requests.j.message of
// cfg.
func (s *Service[R, W, PR, PW]) requestsOf(cfg PR) []write.Write {
	var writes []write.Write
	for i, e := range s.entries(cfg) {
		if e.Disabled {
			continue
		}
		at := []string{"entries", strconv.Itoa(i)}
		request := func(path []string, wm icd.WriteMessage) write.Write {
			return write.Write{
				Path:    slices.Concat(at, path),
				ICD:     e.ICD,
				Message: wm,
				Framed:  s.framed,
				Request: true,
			}
		}
		if e.StartRequest != nil {
			writes = append(writes, request([]string{"start_request"}, *e.StartRequest))
		}
		for j, r := range e.Requests {
			writes = append(writes, request(
				[]string{"requests", strconv.Itoa(j), "message"},
				r.Message,
			))
		}
	}
	return writes
}

func detachRequests(
	ctx context.Context,
	snap gorp.Snapshot,
	r write.Resolver,
	entries []ReadEntry,
) (bool, error) {
	type request struct {
		icd     icd.Key
		message *icd.WriteMessage
	}
	var requests []request
	for i := range entries {
		e := &entries[i]
		if e.StartRequest != nil {
			requests = append(requests, request{icd: e.ICD, message: e.StartRequest})
		}
		for j := range e.Requests {
			requests = append(requests, request{
				icd:     e.ICD,
				message: &e.Requests[j].Message,
			})
		}
	}
	return write.DetachEach(
		ctx,
		snap,
		r,
		requests,
		func(rq request) (icd.Key, icd.WriteMessage, bool) {
			return rq.icd, *rq.message, true
		},
		func(rq request, wm icd.WriteMessage) request {
			*rq.message = wm
			return rq
		},
	)
}

// unclaimed is a message that an entry reads and that has no identifier, prefix, or
// match rule, so a reader takes it for each payload that no other message claims.
type unclaimed struct {
	key  route
	name string
	rule string
	path []string
}

// route is a message of an ICD.
type route struct {
	icd icd.Key
	key icd.MessageKey
}

// ruleOf names the rule that tells the messages of p apart.
func ruleOf(p icd.Payload) string {
	switch p.Variant.(type) {
	case icd.TextPayload:
		return "prefix"
	case icd.JSONPayload:
		return "match rule"
	}
	return "identifier"
}

// routes holds the messages that the enabled entries of a task read with no rule.
type routes struct {
	icds    map[icd.Key]icd.ICD
	reads   []unclaimed
	byKey   map[route]unclaimed
	named   set.Set[route]
	formats set.Set[string]
}

// nameOf names m of ic, with the name of ic when the task reads more than one ICD.
func (r *routes) nameOf(ic icd.ICD, m icd.Message) string {
	if len(r.icds) > 1 {
		return m.Name + " of ICD " + ic.Name
	}
	return m.Name
}

// addReads adds each message that the enabled entries read with no rule, and the
// format of each message that they read.
func (r *routes) addReads(entries []ReadEntry) {
	for i, e := range entries {
		ic, ok := r.icds[e.ICD]
		if e.Disabled || !ok {
			continue
		}
		for k, rm := range e.Messages {
			m, ok := ic.Message(rm.Message)
			if !ok {
				continue
			}
			r.formats.Add(ruleOf(m.Payload))
			key := route{icd: ic.Key, key: rm.Message}
			if _, seen := r.byKey[key]; seen || !icd.Unclaimed(m.Payload) {
				continue
			}
			u := unclaimed{
				key:  key,
				name: r.nameOf(ic, m),
				rule: ruleOf(m.Payload),
				path: []string{
					"entries", strconv.Itoa(i), "messages", strconv.Itoa(k), "message",
				},
			}
			r.reads = append(r.reads, u)
			r.byKey[key] = u
		}
	}
}

// checkReplies marks each read with no rule that a request names as its reply, and
// returns a validation error for a request that names two of them.
func (r *routes) checkReplies(entries []ReadEntry) error {
	for i, e := range entries {
		ic, ok := r.icds[e.ICD]
		if e.Disabled || !ok {
			continue
		}
		for j, rq := range e.Requests {
			m, ok := ic.Message(rq.Message.Message)
			if !ok {
				continue
			}
			var replies []unclaimed
			for _, reply := range lo.Uniq(m.Replies) {
				if u, read := r.byKey[route{icd: ic.Key, key: reply}]; read {
					replies = append(replies, u)
					r.named.Add(u.key)
				}
			}
			if len(replies) < 2 {
				continue
			}
			return validate.PathedError(validate.Errorf(
				"replies %s and %s of message %s both have no %s, so the task cannot "+
					"tell them apart",
				replies[0].name,
				replies[1].name,
				r.nameOf(ic, m),
				replies[0].rule,
			), "entries", strconv.Itoa(i), "requests", strconv.Itoa(j), "message",
				"message")
		}
	}
	return nil
}

// checkNamed returns a validation error when two or more reads have no rule, and a
// request does not name one of them as its reply.
func (r *routes) checkNamed() error {
	if len(r.reads) < 2 {
		return nil
	}
	for k, u := range r.reads {
		if r.named.Contains(u.key) {
			continue
		}
		first, second := r.reads[0], r.reads[k]
		if k == 0 {
			second = r.reads[1]
		}
		return validate.PathedError(validate.Errorf(
			"messages %s and %s both have no %s, and no request names %s as its reply",
			first.name,
			second.name,
			first.rule,
			u.name,
		), u.path...)
	}
	return nil
}

// checkRoutes returns a validation error when the task cannot tell apart the messages
// that the enabled entries of cfg read. When two or more messages have no identifier,
// prefix, or match rule, a request must name each as its reply, and no request may
// name two of them, so the task decodes a payload that no rule claims as the reply of
// the request that waits. It checks nothing when the messages have different formats,
// which the read check refuses.
func (s *Service[R, W, PR, PW]) checkRoutes(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) error {
	entries := s.entries(cfg)
	keys := lo.Uniq(lo.FilterMap(entries, func(e ReadEntry, _ int) (icd.Key, bool) {
		return e.ICD, !e.Disabled
	}))
	if len(keys) == 0 {
		return nil
	}
	icds, err := s.icds.NewRetrieve().
		Where(icd.MatchKeys(keys...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return err
	}
	r := routes{
		icds:    icds,
		byKey:   make(map[route]unclaimed),
		named:   make(set.Set[route]),
		formats: make(set.Set[string]),
	}
	r.addReads(entries)
	if len(r.reads) == 0 || len(r.formats) > 1 {
		return nil
	}
	if err := r.checkReplies(entries); err != nil {
		return err
	}
	return r.checkNamed()
}
