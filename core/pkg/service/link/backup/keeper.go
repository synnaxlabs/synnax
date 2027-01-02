// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup

import (
	"context"
	"fmt"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// lookInterval is the wait between two looks at the backups of a link. The wait
	// after each failed backup doubles from there to maxInterval.
	lookInterval = time.Minute
	maxInterval  = time.Hour
	// linkInterval is the wait after the first look that finds the link down. The wait
	// after each further one doubles from there to lookInterval.
	linkInterval = time.Second
	// linkGrace is how long the link can be down before the status says so. At a start
	// of this Core, its links open a moment after the first look.
	linkGrace = 5 * time.Second
	// statusPrefix starts the key of each status of this package. The key of the link
	// follows.
	statusPrefix = "link_backup:"
	// backupPath is the route of a Core that sends its backup in archiveType.
	backupPath  = "/api/v1/core/backup"
	archiveType = "application/x-tar"
)

// errBusy is returned when the keeper of another link downloads from the same Core.
var errBusy = errors.New("another link makes this backup now")

// failure is an error whose two texts a status shows.
type failure struct{ message, description string }

// Error implements error.
func (f failure) Error() string { return f.message + ": " + f.description }

// shown is what a status says, without its time.
type shown struct {
	name, message, description string
	variant                    status.Variant
	// last is when the newest backup was made, or zero for none.
	last telem.TimeStamp
}

// keeper keeps the newest backups of the Core that one link leads to.
type keeper struct {
	svc  *Service
	link link.Key
	// wake holds a value when the link changed since the last look.
	wake chan struct{}
	// linkWaits holds the waits while the link is down, and waits all others.
	waits, linkWaits breaker.Breaker
	// downSince is when a look first found the link down. It is zero after a look that
	// did not.
	downSince time.Time
	// shown is what the stored status says.
	shown shown
}

func newKeeper(s *Service, key link.Key) (*keeper, error) {
	waits, err := s.newWaits(lookInterval, maxInterval)
	if err != nil {
		return nil, err
	}
	linkWaits, err := s.newWaits(linkInterval, lookInterval)
	if err != nil {
		return nil, err
	}
	return &keeper{
		svc:       s,
		link:      key,
		wake:      make(chan struct{}, 1),
		waits:     waits,
		linkWaits: linkWaits,
	}, nil
}

// newWaits returns waits that double from first to longest.
func (s *Service) newWaits(first, longest time.Duration) (breaker.Breaker, error) {
	return breaker.NewBreaker(breaker.Config{
		BaseInterval: first,
		MaxInterval:  longest,
		Scale:        2,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        s.cfg.Clock,
	})
}

// run looks at the backups that this Core holds until ctx ends, and makes one when it
// is due. It keeps no record of its own, so a deleted file or a new start of this Core
// changes only what the next look finds.
func (k *keeper) run(ctx context.Context) error {
	for {
		err := k.look(ctx)
		down := errors.Is(err, link.ErrDown)
		// What failed on the other Core before a cut can work after it, and a download
		// of another link can end at any time.
		if err == nil || down || errors.Is(err, errBusy) {
			k.waits.Reset()
		}
		waits := &k.linkWaits
		if !down {
			k.linkWaits.Reset()
			waits = &k.waits
		}
		if !waits.WaitOr(ctx, k.wake) {
			return nil
		}
	}
}

// here returns the name of this Core to begin a sentence with. People on other Cores
// read the statuses too, so "this Core" would name the wrong one.
func (s *Service) here(ctx context.Context) string {
	name, _, err := s.cfg.Core.Name(ctx, s.cfg.DB)
	if err != nil && ctx.Err() == nil {
		s.cfg.L.Error("failed to read the name of this Core", zap.Error(err))
	}
	return lo.CoalesceOrEmpty(name, "This Core")
}

// look makes a backup when one is due, deletes those over the number to keep, and shows
// the result. A link that is down shows only after linkGrace.
func (k *keeper) look(ctx context.Context) error {
	var l link.Link
	if err := k.svc.cfg.Link.NewRetrieve().
		Where(link.MatchKeys(k.link)).
		Entry(&l).
		Exec(ctx, k.svc.cfg.DB); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		k.svc.cfg.L.Error("failed to read a link with backups", zap.Error(err))
		return err
	}
	if l.Backups == nil {
		// The Service ends the keeper.
		return nil
	}
	core, err := k.svc.coreOf(ctx, l.Key)
	var newest *Backup
	if err == nil {
		newest, err = k.svc.newest(core)
	}
	err = markHere(err)
	if err == nil && k.due(newest, l.Backups.Interval) {
		newest, err = k.backUp(ctx, l, newest)
	}
	var (
		pruneErr error
		lim      = limit{most: l}
	)
	if newest != nil {
		lim, pruneErr = k.prune(ctx, l, *newest)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errBusy) {
		// The status stays until a later look finds how that download ended.
		k.downSince = time.Time{}
		return err
	}
	now, down := k.svc.cfg.Clock.Now(), errors.Is(err, link.ErrDown)
	if !down {
		k.downSince = time.Time{}
	} else if k.downSince.IsZero() {
		k.downSince = now
	}
	if down && now.Sub(k.downSince) < linkGrace {
		return err
	}
	k.show(ctx, l, lim, newest, errors.Combine(err, pruneErr))
	// An old backup that stays must not make the next one late.
	return err
}

// coreOf returns the cluster key of the Core that the link with key led to at its last
// contact, or the zero key before the first one.
func (s *Service) coreOf(ctx context.Context, key link.Key) (uuid.UUID, error) {
	var st link.Status
	if err := s.cfg.Status.NewRetrieve[link.StatusDetails]().
		Where(status.MatchOwners[link.StatusDetails](link.ResourceID(key))).
		Entry(&st).
		Exec(ctx, s.cfg.DB); err != nil {
		return uuid.Nil(), errors.Skip(err, query.ErrNotFound)
	}
	if st.Details.Cluster == nil {
		return uuid.Nil(), nil
	}
	return *st.Details.Cluster, nil
}

// due reports whether the next backup is due, with newest as the newest one. When
// newest is from the future, the clock of this Core was set back, and this Core made no
// backup since. The next one is then due at once.
func (k *keeper) due(newest *Backup, interval telem.TimeSpan) bool {
	if newest == nil {
		return true
	}
	now := telem.NewTimeStamp(k.svc.cfg.Clock.Now())
	return newest.Time.After(now) || !now.Before(newest.Time.Add(interval))
}

// backUp downloads a backup of the Core of l and keeps it. It returns the newest backup
// of that Core, which is newest when nothing new was made. The Core that answers says
// which one it is, and can be another one than at the last contact.
func (k *keeper) backUp(
	ctx context.Context,
	l link.Link,
	newest *Backup,
) (*Backup, error) {
	session, err := k.svc.cfg.Link.Session(ctx, l.Key)
	if err != nil {
		return newest, err
	}
	defer session.Close()
	core, err := session.Core(ctx)
	if err != nil {
		return newest, err
	}
	release, ok := k.svc.claim(core)
	if !ok {
		return newest, errBusy
	}
	defer release()
	if newest, err = k.svc.newest(core); err != nil {
		return nil, markHere(err)
	}
	if !k.due(newest, l.Backups.Interval) {
		return newest, nil
	}
	if err = k.svc.checkRoom(newest); err != nil {
		return newest, err
	}
	at := telem.NewTimeStamp(k.svc.cfg.Clock.Now().Truncate(time.Second))
	body, err := session.Download(ctx, backupPath, archiveType, struct{}{})
	if errors.Is(err, access.ErrDenied) {
		return newest, failure{
			message: "Not allowed to back up " + l.Name,
			description: fmt.Sprintf(
				"The user %[1]s of %[2]s may not create backups. Ask an Owner of "+
					"%[2]s to give this user a role with `create` on backups.",
				session.User().Name, l.Name,
			),
		}
	}
	if err != nil {
		return newest, err
	}
	made, err := k.svc.store(l, Key{Core: core, Time: at}, body)
	if closeErr := body.Close(); closeErr != nil {
		k.svc.cfg.L.Warn("failed to close a download", zap.Error(closeErr))
	}
	if err != nil {
		return newest, err
	}
	return &made, nil
}

// claim makes the caller the only one that downloads from the Core with the given
// cluster key, until release. ok is false when another one does.
func (s *Service) claim(core uuid.UUID) (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.downloading.Contains(core) {
		return nil, false
	}
	s.downloading.Add(core)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.downloading.Remove(core)
	}, true
}

// limit says how many backups of a Core this Core keeps.
type limit struct {
	// most is the link that asks for the largest number, which holds.
	most link.Link
	// blocker is the name of the link that stops each delete, or empty for none.
	blocker string
}

// prune removes the oldest backups of the Core of newest over the number to keep. Of
// several links to that Core, the largest number holds, and only the link with the
// lowest key deletes. A link that never told its Core can lead to this one too: its
// number counts, and nothing is deleted while its key is lower still. prune reads the
// links again, since l can be older than a download.
func (k *keeper) prune(
	ctx context.Context,
	l link.Link,
	newest Backup,
) (limit, error) {
	links, err := k.svc.links(ctx)
	if err != nil {
		return limit{most: l}, markHere(err)
	}
	own, ok := lo.Find(links, func(o link.Link) bool { return o.Key == l.Key })
	if !ok {
		// The link keeps no backups any more.
		return limit{most: l}, nil
	}
	var (
		lim    = limit{most: own}
		lowest = own.Key
		lost   []link.Link
	)
	for _, other := range links {
		if other.Key == own.Key {
			continue
		}
		core, err := k.svc.coreOf(ctx, other.Key)
		if err != nil {
			return lim, markHere(err)
		}
		if core != newest.Core && core != uuid.Nil() {
			continue
		}
		if other.Backups.Keep > lim.most.Backups.Keep {
			lim.most = other
		}
		if core == uuid.Nil() {
			lost = append(lost, other)
		} else if other.Key.Compare(lowest) < 0 {
			lowest = other.Key
		}
	}
	if blocker, ok := lo.Find(lost, func(o link.Link) bool {
		return o.Key.Compare(lowest) < 0
	}); ok {
		lim.blocker = blocker.Name
	}
	if lim.blocker != "" || lowest != own.Key {
		return lim, nil
	}
	if err = k.svc.prune(newest.Core, lim.most.Backups.Keep); err != nil {
		return lim, failure{
			message: "Failed to delete an old backup of " + l.Name,
			description: k.svc.here(ctx) + " has a new backup, but it cannot delete " +
				"an older one: " + err.Error() + ". It tries again within a minute.",
		}
	}
	return lim, nil
}

// show stores the status of the backups of l when it says something new: newest is the
// newest backup that this Core holds, lim says how many it keeps, and err is what
// failed, if anything.
func (k *keeper) show(
	ctx context.Context,
	l link.Link,
	lim limit,
	newest *Backup,
	err error,
) {
	now := shown{name: l.Name}
	details := StatusDetails{Link: l.Key}
	if newest != nil {
		now.last, details.Last = newest.Time, &newest.Time
	}
	here := k.svc.here(ctx)
	now.variant, now.message, now.description = describe(l.Name, here, err)
	switch {
	case err != nil:
	case lim.blocker != "":
		now.description = fmt.Sprintf(
			"%s deletes no old backup until the link %s connects, since that link "+
				"can lead to the same Core.", here, lim.blocker,
		)
	case lim.most.Key != l.Key:
		now.description = fmt.Sprintf(
			"%s keeps the newest %d backups, as many as the link %s asks for.",
			here, lim.most.Backups.Keep, lim.most.Name,
		)
	}
	if now == k.shown {
		return
	}
	if err = k.svc.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return k.svc.cfg.Status.NewWriter(tx).Set(ctx, &status.Status[StatusDetails]{
			Key:         statusPrefix + l.Key.String(),
			Name:        now.name,
			Variant:     now.variant,
			Message:     now.message,
			Description: now.description,
			Time:        telem.NewTimeStamp(k.svc.cfg.Clock.Now()),
			Details:     details,
		})
	}); err != nil {
		k.svc.cfg.L.Error("failed to store the status of a backup", zap.Error(err))
		return
	}
	k.shown = now
}

// describe returns the status of the backups of the Core with the given name, after a
// look of the Core with the name here that ended with err.
func describe(
	name, here string,
	err error,
) (_ status.Variant, message, description string) {
	failed := "Failed to back up " + name
	if err == nil {
		return status.VariantSuccess, "Backed up " + name, ""
	}
	if f, ok := errors.AsType[failure](err); ok {
		return status.VariantError, f.message, f.description
	}
	switch {
	case errors.Is(err, link.ErrDown):
		return status.VariantWarning, "Not backed up", "The link to " + name +
			" does not work: " + err.Error() + ". " + here + " tries again within a minute."
	case errors.Is(err, freighter.ErrInterrupted):
		return status.VariantWarning, "Not backed up", "The download from " + name +
			" was cut short. " + here + " tries again soon."
	case errors.Is(err, storage.ErrInvalidBackup):
		return status.VariantError, failed, name +
			" sent a backup that is not whole. " + here + " did not keep it: " +
			err.Error() + "."
	case errors.Is(err, errHere) && errors.Is(err, storage.ErrDiskFull):
		return status.VariantError, failed, here + " has no room: " + err.Error() +
			". Free space on " + here + ", or delete old backups."
	case errors.Is(err, errHere):
		return status.VariantError, failed, here + " cannot keep the backup: " +
			err.Error() + "."
	default:
		return status.VariantError, failed, name + " did not send a backup: " +
			err.Error() + "."
	}
}
