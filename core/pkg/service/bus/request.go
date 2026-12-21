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
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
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

// unrouted is a message that an entry reads and that has no identifier, prefix, or
// match rule, so a reader takes it for each payload that no other message claims.
type unrouted struct {
	icd  icd.Key
	key  icd.MessageKey
	name string
	rule string
	path []string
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

// checkRoutes returns a validation error, unless keep goes on past it, when the task
// cannot tell apart the messages that the enabled entries of cfg read. When two or more
// messages have no identifier, prefix, or match rule, a request must name each as its
// reply, and no request may name two of them, so the task decodes a payload that no
// rule claims as the reply of the request that waits. It checks nothing when the
// messages have different formats, which the read check refuses.
func (s *Service[R, W, PR, PW]) checkRoutes(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
	keep config.Keep,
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
	several := len(icds) > 1
	nameOf := func(ic icd.ICD, m icd.Message) string {
		if several {
			return m.Name + " of ICD " + ic.Name
		}
		return m.Name
	}
	type message struct {
		icd icd.Key
		key icd.MessageKey
	}
	var (
		reads   []unrouted
		byKey   = make(map[message]unrouted)
		named   = make(set.Set[message])
		formats = make(set.Set[string])
		failed  = func(err error, path []string) error {
			err = validate.PathedError(err, path...)
			if keep != nil && keep(err) {
				return nil
			}
			return err
		}
	)
	for i, e := range entries {
		ic, ok := icds[e.ICD]
		if e.Disabled || !ok {
			continue
		}
		for k, rm := range e.Messages {
			m, ok := ic.Message(rm.Message)
			if ok {
				formats.Add(ruleOf(m.Payload))
			}
			key := message{icd: ic.Key, key: rm.Message}
			if _, seen := byKey[key]; !ok || seen || !icd.Unclaimed(m.Payload) {
				continue
			}
			u := unrouted{
				icd:  ic.Key,
				key:  rm.Message,
				name: nameOf(ic, m),
				rule: ruleOf(m.Payload),
				path: []string{
					"entries", strconv.Itoa(i), "messages", strconv.Itoa(k), "message",
				},
			}
			reads = append(reads, u)
			byKey[key] = u
		}
	}
	if len(reads) == 0 || len(formats) > 1 {
		return nil
	}
	for i, e := range entries {
		ic, ok := icds[e.ICD]
		if e.Disabled || !ok {
			continue
		}
		for j, r := range e.Requests {
			m, ok := ic.Message(r.Message.Message)
			if !ok {
				continue
			}
			var replies []unrouted
			for _, reply := range lo.Uniq(m.Replies) {
				if u, read := byKey[message{icd: ic.Key, key: reply}]; read {
					replies = append(replies, u)
					named.Add(message{icd: u.icd, key: u.key})
				}
			}
			if len(replies) < 2 {
				continue
			}
			if err = failed(validate.Errorf(
				"replies %s and %s of message %s both have no %s, so the task cannot "+
					"tell them apart",
				replies[0].name,
				replies[1].name,
				nameOf(ic, m),
				replies[0].rule,
			), []string{
				"entries", strconv.Itoa(i), "requests", strconv.Itoa(j), "message",
				"message",
			}); err != nil {
				return err
			}
		}
	}
	if len(reads) < 2 {
		return nil
	}
	for k, u := range reads {
		if named.Contains(message{icd: u.icd, key: u.key}) {
			continue
		}
		first, second := reads[0], u
		if k == 0 {
			first, second = u, reads[1]
		}
		if err = failed(validate.Errorf(
			"messages %s and %s both have no %s, and no request names %s as its reply",
			first.name,
			second.name,
			first.rule,
			u.name,
		), u.path); err != nil {
			return err
		}
	}
	return nil
}
