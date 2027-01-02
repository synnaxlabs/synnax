// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// statusKey returns the key of the status that says how far the copies over the link
// with key are.
func statusKey(key link.Key) status.Key { return "replication:" + key.String() }

// problem is what a person must know of the copies. Its texts are for a person. The
// variant of its status is an error when some data is not copied until a person acts,
// and a warning when all data is copied or the copy goes on by itself.
type problem struct{ message, description string }

// backState says how a read-back goes. The zero value is no read-back.
type backState struct {
	text string
	// misses is true when samples are not back, for a reason that a person must know.
	misses bool
	// retries is true when this Core tries again by itself to get them.
	retries bool
}

// status returns the variant and the message of a status that says only b.
func (b backState) status() (status.Variant, string) {
	switch {
	case b.misses && b.retries:
		return status.VariantWarning, "Some samples are not back"
	case b.misses:
		return status.VariantError, "Some samples are not back"
	}
	return status.VariantSuccess, "Read samples back"
}

// shown is what a status says, without its time and the name of its link.
type shown struct {
	variant status.Variant
	problem problem
	details Details
}

// reporter owns the status of the copies over one link. It is safe for concurrent use.
type reporter struct {
	cfg      Config
	link     link.Key
	progress *registry
	mu       sync.Mutex
	// shown is what the stored status says.
	shown shown
}

func newReporter(cfg Config, key link.Key, progress *registry) *reporter {
	return &reporter{cfg: cfg, link: key, progress: progress}
}

// set stores the status when it differs from the last one. The Core never reads it
// back.
func (r *reporter) set(
	ctx context.Context,
	variant status.Variant,
	p problem,
	details Details,
) {
	r.mu.Lock()
	defer r.mu.Unlock()
	details.Link = r.link
	now := shown{variant: variant, problem: p, details: details}
	if now == r.shown {
		return
	}
	if err := r.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var l link.Link
		if err := r.cfg.Link.NewRetrieve().
			Where(link.MatchKeys(r.link)).
			Entry(&l).
			Exec(ctx, tx); err != nil {
			// The status went with its link.
			return errors.Skip(err, query.ErrNotFound)
		}
		return r.cfg.Status.NewWriter(tx).Set(ctx, &status.Status[Details]{
			Key:         statusKey(r.link),
			Name:        l.Name,
			Variant:     variant,
			Message:     p.message,
			Description: p.description,
			Time:        telem.Now(),
			Details:     details,
		})
	}); err != nil {
		if ctx.Err() == nil {
			r.cfg.L.Error("failed to store the status of a copy", zap.Error(err))
		}
		return
	}
	r.shown = now
}

// end deletes the status of a link that has no policy any more. After a read-back it
// says instead how that went.
func (r *reporter) end() {
	// The ctx of the worker has ended.
	ctx := context.Background()
	if p, ok := r.progress.of(r.link); ok {
		if back := p.backState(); back.text != "" {
			variant, message := back.status()
			r.set(ctx, variant, problem{message, back.text}, p.details())
			return
		}
	}
	if err := r.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return r.cfg.Status.NewWriter(tx).Delete(ctx, statusKey(r.link))
	}); err != nil {
		r.cfg.L.Error("failed to delete the status of a copy", zap.Error(err))
	}
}

// comparing says that this Core does not know now what the other one misses.
var comparing = problem{
	"Comparing with the other Core",
	"This Core does not know yet which samples are missing there.",
}

// compare shows comparing when a copy starts. A problem that the worker showed stays
// until it knows more.
func (r *reporter) compare(ctx context.Context) {
	r.mu.Lock()
	before := r.shown.variant
	r.mu.Unlock()
	if before != status.VariantWarning && before != status.VariantError {
		r.stop(ctx, status.VariantSuccess, comparing)
	}
}

// fail shows err, which ended the worker's last try.
func (r *reporter) fail(ctx context.Context, err error) {
	var f failure
	if errors.As(err, &f) {
		r.stop(ctx, status.VariantError, problem(f))
		return
	}
	r.wait(ctx, err)
}

// wait shows err, which stops the copies until a new try works.
func (r *reporter) wait(ctx context.Context, err error) {
	variant, p := waiting(err)
	r.stop(ctx, variant, p)
}

// stop shows p while nothing is copied, with how far the copies got before.
func (r *reporter) stop(ctx context.Context, variant status.Variant, p problem) {
	var details Details
	if known, ok := r.progress.of(r.link); ok {
		details = known.details()
		p.description = joinTexts(p.description, known.backState().text)
	}
	r.set(ctx, variant, p, details)
}

// waiting returns the variant and the problem of err, which stops every copy.
func waiting(err error) (status.Variant, problem) {
	if link.IsDisconnected(err) {
		return status.VariantWarning, problem{
			"The link is not connected",
			"The copies go on by themselves when it is connected again. Settings shows " +
				"why it is not.",
		}
	}
	if errors.Is(err, access.ErrDenied) {
		return status.VariantError, problem{
			"The user of the link cannot copy",
			"Nothing is copied until the other Core gives that user access. Then this " +
				"Core goes on by itself. " + errorText(
				err,
			),
		}
	}
	return status.VariantWarning, problem{
		"Cannot copy now",
		"This Core tries again by itself. " + errorText(err),
	}
}

// show stores what s, the state of the engine that copies to to, and those of its
// ranges say. isCurrent is false when the policies cover something else than to, so
// that nobody knows yet what waits.
func (r *reporter) show(
	ctx context.Context,
	to target,
	s engine.State,
	rs ranges.State,
	isCurrent bool,
) {
	details := to.progress.details()
	details.Ranges = uint32(rs.Waiting)
	back := to.progress.backState()
	if variant, p, ok := worst(to, s, rs, back); ok {
		p.description = joinTexts(p.description, back.text)
		r.set(ctx, variant, p, details)
		return
	}
	p := problem{message: "Nothing waits to be copied"}
	switch {
	case !to.hasRules:
		p.message = "Reading samples back"
	case !isCurrent:
		p = comparing
	case len(to.here) == 0:
		p = problem{
			"No channels to copy yet",
			"The policies cover no channel with stored samples. The copy begins by " +
				"itself when you make one.",
		}
	case !s.Counted:
		p.message = "Copying older samples"
		p.description = "How many are left is not counted yet."
	case details.Owing > 0:
		p.message = "Copying older samples"
		p.description = count(int(details.Owing), "channel") + " still miss some."
	}
	p.description = joinTexts(p.description, back.text)
	r.set(ctx, status.VariantSuccess, p, details)
}

// worst returns the problem that a person must see first, with its variant, and false
// when there is none. It says what waits on this Core because of it: a retention rule
// deletes no sample here that the other Core still misses. The caller adds the text of
// back.
func worst(
	to target,
	s engine.State,
	rs ranges.State,
	back backState,
) (status.Variant, problem, bool) {
	// Nothing is copied meanwhile, so this hides the rest.
	if err := cmp.Or(s.Err, to.failure); err != nil {
		variant, p := waiting(err)
		return variant, p, true
	}
	if p, ok := blocked(to, s, rs); ok {
		return status.VariantError, p, true
	}
	variant, message := back.status()
	if variant == status.VariantError {
		return variant, problem{message: message}, true
	}
	if p, ok := slowed(to, s, rs); ok {
		return status.VariantWarning, p, true
	}
	return variant, problem{message: message}, back.misses
}

// isRecent reports whether what the engine saw last at the time at still counts.
func isRecent(at telem.TimeStamp) bool {
	return at != 0 && telem.Since(at) < problemAge
}

// blocked returns the first problem that keeps data from being copied until a person
// acts, and false when there is none.
func blocked(to target, s engine.State, rs ranges.State) (problem, bool) {
	refused := to.progress.refusals()
	switch {
	case isRecent(s.Unsaved):
		return problem{
			"The disk of " + to.there + " is full",
			"It stores no more samples. Free space there. The samples wait on this " +
				"Core until then, and are lost there when this Core deletes them first.",
		}, true
	case len(refused) > 0:
		return refusedUnits(to, refused), true
	case to.unlicensed > 0:
		return problem{
			count(to.unlicensed, "channel") + " not copied",
			"The license of " + to.there + " allows no more channels. Copy fewer " +
				"channels, or activate a license there that allows more. " + holds,
		}, true
	case lo.SomeBy(to.taken, func(t takenPath) bool { return t.isMissing }):
		return taken(to), true
	case rs.Refused > 0:
		return problem{"Some ranges are not copied", rs.Problem}, true
	}
	if n := to.progress.deletedThere(); n > 0 {
		return problem{
			countWere(n, "channel") + " deleted on " + to.there,
			"This Core does not copy them. To copy them again, choose \"Copy again\".",
		}, true
	}
	return problem{}, false
}

// slowed returns the first problem that goes away by itself, or that keeps no data from
// being copied, and false when there is none.
func slowed(to target, s engine.State, rs ranges.State) (problem, bool) {
	switch {
	case isRecent(s.Refused):
		return problem{
			"Another writer controls copies on " + to.there,
			"New samples do not show live there until the other writer releases the " +
				"channels. That Core still stores them.",
		}, true
	case isRecent(s.Dropped):
		return problem{
			"The connection to " + to.there + " is too slow",
			"Live samples are more than 2 s late, so some of them wait and go later. " +
				"Copy fewer channels, or fewer samples of some of them.",
		}, true
	case len(to.taken) > 0:
		return taken(to), true
	case to.namesNothing:
		return problem{
			"The policies name nothing to copy",
			"All that they named is deleted here. Choose what to copy, or delete the " +
				"policies.",
		}, true
	case rs.Problem != "":
		return problem{"Some ranges are not copied", rs.Problem}, true
	}
	return problem{}, false
}

// holds says what a copy that cannot go on keeps here.
const holds = "Retention rules here keep the samples of these channels meanwhile."

// refusedUnits names the first channel whose units the other Core refused.
func refusedUnits(to target, refused map[channel.Key]string) problem {
	p := problem{message: count(len(refused), "channel") + " not copied"}
	for _, c := range to.here {
		if why, ok := refused[c.Key()]; ok {
			p.description = fmt.Sprintf(
				"%s refused the units of `%s`: %s. The copy goes on by itself once it "+
					"takes them. %s", to.there, c.Name, why, holds,
			)
			break
		}
	}
	return p
}

// taken names one of the taken paths, as one folder can stop hundreds of channels. A
// path that keeps samples here comes first.
func taken(to target) problem {
	verb := " are"
	if len(to.taken) == 1 {
		verb = " is"
	}
	first := lo.FindOrElse(
		to.taken, to.taken[0], func(t takenPath) bool { return t.isMissing },
	)
	text := fmt.Sprintf(
		"`%s` (%s): %s", first.path, count(len(first.channels), "channel"),
		first.reason,
	)
	if more := len(to.taken) - 1; more > 0 {
		text += " " + count(more, "more path") + " cannot be used."
	}
	if first.isMissing {
		text += " " + holds
	}
	return problem{
		count(len(to.taken), "path") + verb + " not free on " + to.there, text,
	}
}

// errorText returns a sentence with the text of err, so that another one can follow.
func errorText(err error) string {
	return "The error is: " + strings.TrimSuffix(err.Error(), ".") + "."
}

// joinTexts joins two texts that can be empty.
func joinTexts(a, b string) string {
	return strings.TrimSpace(a + " " + b)
}
