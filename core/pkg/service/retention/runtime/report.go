// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
)

// report stores the status of the rule of res when it says something new and the rule
// still exists.
func (s *Service) report(ctx context.Context, res result, now telem.TimeStamp) error {
	var (
		id   = retention.ResourceID(res.rule.Key)
		r    = s.recent[res.rule.Key]
		next = s.newStatus(ctx, res, r.last, now)
	)
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		found, err := s.cfg.Retention.Resources().Retrieve(ctx, tx, []resource.ID{id})
		if err != nil || len(found) == 0 {
			return err
		}
		next.Name = found[0].Name
		if next.Variant == r.status.Variant && next.Name == r.status.Name &&
			next.Message == r.status.Message &&
			next.Description == r.status.Description {
			return nil
		}
		return s.cfg.Status.NewWriter(tx).Set(ctx, &next)
	}); err != nil {
		return err
	}
	r.status = next
	s.recent[res.rule.Key] = r
	return nil
}

// newStatus returns the status of the rule of res, without its name. It says the most
// urgent thing: a failure, then what waits, then the last delete.
func (s *Service) newStatus(
	ctx context.Context,
	res result,
	last deletion,
	now telem.TimeStamp,
) status.Status[any] {
	st := status.Status[any]{
		Owner:   new(retention.ResourceID(res.rule.Key)),
		Time:    now,
		Variant: status.VariantWarning,
	}
	switch {
	case res.err != nil:
		st.Variant = status.VariantError
		st.Message = "Failed to delete old data"
		st.Description = "The Core tries again within an hour. The error was: " +
			s.describe(ctx, res.err)
	case len(res.refused) > 0:
		st.Message = "Failed to delete the old data of " +
			count(len(res.refused), "channel")
		st.Description = "The Core tries again within an hour. The errors were:\n" +
			strings.Join(lo.Map(res.refused, func(err error, _ int) string {
				return s.describe(ctx, err)
			}), "\n")
	case res.heldUntil != 0:
		st.Message = "Waiting to delete a lot of data"
		st.Description = fmt.Sprintf(
			"The retention rules would delete more than half of all stored data. This "+
				"rule deletes %s on %s. To keep the data, change or delete the rule "+
				"before then.",
			res.size,
			date(max(res.heldUntil, res.coverage.Starts)),
		)
	case !res.started(now):
		st.Variant = status.VariantInfo
		st.Message = "Not started"
		st.Description = fmt.Sprintf(
			"This rule starts on %s. Now it would delete %s.",
			date(res.coverage.Starts),
			res.size,
		)
	case len(res.waitsFor) > 0:
		st.Message = "Old data waits for " + strings.Join(res.waitsFor, ", ")
		st.Description = "Some old data was not read yet. The Core deletes it once it " +
			"was, or when the disk is full."
	case res.lost > 0:
		st.Message = "Data is no longer kept"
		st.Description = fmt.Sprintf(
			"%s lost its range or its label, or its channel is new to this rule. The "+
				"rule deletes it within 24 hours. To keep it, undo that change.",
			res.lost,
		)
	default:
		st.Variant = status.VariantSuccess
		st.Message, st.Description = last.describe()
	}
	return st
}

// describe returns the text of the status of a rule that has nothing left to delete.
func (d deletion) describe() (message, description string) {
	if d.size > 0 {
		return "Deleted " + d.size.String(), fmt.Sprintf(
			"On %s, this rule deleted data from before %s.",
			date(d.at),
			date(d.before),
		)
	}
	return "Nothing to delete", "No stored data is older than this rule keeps."
}

// describe returns the message of err as a sentence with the names of its channels.
func (s *Service) describe(ctx context.Context, err error) string {
	return stringer.Sentence(
		errors.MessageWithout(s.cfg.Channel.NameErrors(ctx, err, nil), nil),
	)
}

func date(ts telem.TimeStamp) string {
	return ts.Time().Local().Format("Jan 2, 3:04 PM MST")
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
