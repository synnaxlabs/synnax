// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"context"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Updater changes the version of the Core. An update stops the Core, so each update is
// a process of its own, which shows its steps in update.json.
type Updater struct {
	// Check returns why the operating system would not start the Core after an update,
	// such as a hold.
	//
	// [REQUIRED]
	Check func() error
	// Update starts the update to a version, and returns the ID of its process. With
	// whenIdle, the update waits until nothing records.
	//
	// [REQUIRED]
	Update func(version string, whenIdle bool) (process uint32, err error)
	// Resume starts the update that waits, and returns the ID of its process.
	//
	// [REQUIRED]
	Resume func() (process uint32, err error)
	// Cancel removes the update that waits.
	//
	// [REQUIRED]
	Cancel func(context.Context) error
}

const (
	defaultUpdateTimeout = 45 * time.Second
	updateInterval       = 100 * time.Millisecond
)

// maxVersion is the length of the longest version that a client can ask for.
const maxVersion = 40

// ErrUnconfirmed is returned when an updater started, but update.json did not show its
// update before the request ended. The updater can still begin.
var ErrUnconfirmed = errors.New("the update can still begin")

var errNotWaiting = errors.Wrap(query.ErrNotFound, "no update waits")

// UpdateOptions are the options of an update that a client asks for.
type UpdateOptions struct {
	// WhenIdle is whether the update waits until nothing records.
	WhenIdle bool
	// Encrypted is whether the connection of the client is encrypted up to this Core.
	Encrypted bool
}

// Update starts the update of the Core to a version, such as 0.64.0, and returns once
// update.json shows it.
//
// Update refuses when the Core has an UpdateBlock, for a version that is not newer than
// its own or that the Core refuses, while another update goes on or waits, during a
// move of the data, and under a hold. It returns ErrUnconfirmed when it cannot tell
// whether the update began.
func (s *Service) Update(ctx context.Context, to string, opts UpdateOptions) error {
	release, err := s.acquire(opts.Encrypted)
	if err != nil {
		return err
	}
	defer release()
	if err = s.checkVersion(to); err != nil {
		return err
	}
	if err = s.checkNotRefused(to); err != nil {
		return err
	}
	return s.startUpdater(ctx, s.checkFree, func() (uint32, error) {
		return s.cfg.Updater.Update(to, opts.WhenIdle)
	})
}

// ResumeUpdate starts the update that waits now, and returns once update.json shows
// that. It interrupts what the Core records. It fails as Update does, and when no
// update waits.
func (s *Service) ResumeUpdate(ctx context.Context, encrypted bool) error {
	release, err := s.acquire(encrypted)
	if err != nil {
		return err
	}
	defer release()
	return s.startUpdater(ctx, s.checkWaiting, s.cfg.Updater.Resume)
}

// CancelUpdate removes the update that waits. It refuses when the Core has an
// UpdateBlock, and when no update waits.
func (s *Service) CancelUpdate(ctx context.Context, encrypted bool) error {
	release, err := s.acquire(encrypted)
	if err != nil {
		return err
	}
	defer release()
	if err = s.checkWaiting(); err != nil {
		return err
	}
	return s.cfg.Updater.Cancel(ctx)
}

// acquire keeps every other request to change the version out until the caller calls
// release. It returns an error when the Core has an UpdateBlock.
func (s *Service) acquire(encrypted bool) (release func(), err error) {
	if blocks := s.updateBlocks(encrypted); len(blocks) > 0 {
		return nil, blocks[0].err()
	}
	if !s.updating.TryLock() {
		return nil, errors.New(
			"another request changes the version of the Core at this moment",
		)
	}
	return s.updating.Unlock, nil
}

// updateBlocks returns the reasons why a client cannot change the version of the Core.
func (s *Service) updateBlocks(encrypted bool) []UpdateBlock {
	if s.cfg.Updater == nil {
		return []UpdateBlock{UpdateBlockNoService}
	}
	blocks := []UpdateBlock{}
	if !ConsoleUpdates(s.cfg.ConfigPath) {
		blocks = append(blocks, UpdateBlockSettingOff)
	}
	if !encrypted {
		blocks = append(blocks, UpdateBlockNotEncrypted)
	}
	return blocks
}

func (b UpdateBlock) err() error {
	switch b {
	case UpdateBlockNoService:
		return invalid(
			"only a Core that is a service of Windows or macOS updates from the Console",
		)
	case UpdateBlockSettingOff:
		return invalid(
			"updates from the Console are off. An administrator can turn them on in " +
				"Synnax Core Manager on the computer of the Core",
		)
	case UpdateBlockNotEncrypted:
		return invalid(
			"the connection to the Core is not encrypted. Connect with TLS, or use " +
				"Synnax Core Manager on the computer of the Core",
		)
	default:
		return invalid("the Core cannot update: " + string(b))
	}
}

func (s *Service) checkVersion(to string) error {
	own := s.cfg.Reporter.cfg.Version
	switch {
	case !version.Valid(to) || len(to) > maxVersion:
		return invalid("the version is not one of a release, such as 0.64.0")
	case version.Compare(to, own) < 0:
		return invalid("Core " + to + " is older than this Core, which is " + own)
	case version.Compare(to, own) == 0:
		return invalid("this Core has version " + own + " already")
	default:
		return nil
	}
}

// checkNotRefused returns an error when the Core refuses version to, because an update
// to it failed. The updater refuses it too, but it would write its refusal over the
// cause of the failure in update.json.
func (s *Service) checkNotRefused(to string) error {
	refused, err := refusedVersion(s.cfg.Reporter.cfg.Data)
	if err != nil || lo.FromPtr(refused) != to {
		return err
	}
	return invalid("an update to Core " + to + " failed before. Fix the cause. Then " +
		"allow this version again on the computer of the Core, in Synnax Core Manager " +
		"or with `synnax update retry`")
}

// refusedVersion returns the version whose update of the data in dir failed. It returns
// nil when there is none.
func refusedVersion(dir string) (*string, error) {
	if dir == "" {
		return nil, nil
	}
	backups, err := storage.NewBackups(storage.BackupsConfig{Dirname: dir})
	if err != nil {
		return nil, err
	}
	failed, err := backups.FailedVersion()
	if err != nil || failed == "" {
		return nil, err
	}
	return &failed, nil
}

func invalid(message string) error {
	return errors.Mark(errors.New(message), validate.ErrValidation)
}

// checkFree returns an error while an update waits or goes on.
func (s *Service) checkFree() error {
	update, err := s.readUpdate()
	if err != nil || update == nil {
		return err
	}
	if update.Phase == UpdatePhaseWaiting {
		return errors.Newf(
			"the update to Core %s waits until nothing records. Install it now, or "+
				"cancel it first",
			lo.FromPtr(update.To),
		)
	}
	return update.checkEnded()
}

// checkWaiting returns an error when no update waits.
func (s *Service) checkWaiting() error {
	update, err := s.readUpdate()
	if err != nil {
		return err
	}
	if update == nil {
		return errNotWaiting
	}
	if update.Phase == UpdatePhaseWaiting {
		return nil
	}
	return errors.Combine(update.checkEnded(), errNotWaiting)
}

// CheckUpdate returns an error while an updater changes the version of the Core with
// the state folder dir. An update that waits does not count.
func CheckUpdate(dir string) error {
	update, err := ReadUpdate(dir)
	if err != nil || update == nil {
		return err
	}
	return update.checkEnded()
}

// checkEnded returns an error while the updater of u works.
func (u Update) checkEnded() error {
	if u.Phase != UpdatePhaseRunning {
		return nil
	}
	if live, err := u.live(); err != nil || !live {
		return err
	}
	return errors.New("an update or an undo of the Core is in progress")
}

func (s *Service) readUpdate() (*Update, error) {
	if s.cfg.Reporter.cfg.Dir == "" {
		return nil, nil
	}
	return ReadUpdate(s.cfg.Reporter.cfg.Dir)
}

// shownUpdate returns the update that a client must see. An update that the Core cannot
// read must not hide the state of the Core, so that is only a warning.
func (s *Service) shownUpdate() *Update {
	update, err := s.readUpdate()
	live := false
	if err == nil && update != nil && update.Phase == UpdatePhaseRunning {
		live, err = update.live()
	}
	s.warn(&s.unread.update, "failed to read the last update of the Core", err)
	if err != nil || update == nil {
		return nil
	}
	return update.shown(live, s.cfg.Reporter.cfg.Version)
}

// shown returns u as a client must see it, or nil when u no longer matters for a Core
// with version own. live is whether the updater works.
func (u Update) shown(live bool, own string) *Update {
	if u.Phase == UpdatePhaseWaiting || live {
		return &u
	}
	if u.Phase == UpdatePhaseDone || lo.FromPtr(u.To) == own {
		return nil
	}
	if u.Phase == UpdatePhaseRunning {
		u.Phase = UpdatePhaseFailed
		u.Error = new("the updater stopped before the end of the update")
	}
	return &u
}

// startUpdater starts a process that changes the version, and returns once update.json
// shows it. check returns why the process would refuse to work.
func (s *Service) startUpdater(
	ctx context.Context,
	check func() error,
	start func() (process uint32, err error),
) error {
	checkAll := func() error {
		if err := check(); err != nil {
			return err
		}
		// The updater cannot work during a move of the data.
		if err := CheckMove(s.cfg.Reporter.cfg.Dir); err != nil {
			return err
		}
		return s.cfg.Updater.Check()
	}
	if err := checkAll(); err != nil {
		return err
	}
	began := telem.NewTimeStamp(time.Now())
	process, err := start()
	if err != nil {
		return err
	}
	shown, err := s.awaitUpdater(ctx, process, began)
	if err != nil || shown {
		return err
	}
	// The updater writes nothing over the update of another one, so what stopped it
	// can be in update.json now.
	if err = checkAll(); err != nil {
		return err
	}
	return errors.New(
		"the updater ended before it began the update. Try again. If it ends again, " +
			"use Synnax Core Manager on the computer of the Core",
	)
}

// awaitUpdater waits until the given process writes update.json, and returns whether it
// did that before it ended. It returns ErrUnconfirmed when ctx ends first.
func (s *Service) awaitUpdater(
	ctx context.Context,
	process uint32,
	began telem.TimeStamp,
) (bool, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, s.cfg.UpdateTimeout, errors.Newf(
		"the updater did not begin the update within %s. It can still begin",
		s.cfg.UpdateTimeout,
	))
	defer cancel()
	ticker := time.NewTicker(updateInterval)
	defer ticker.Stop()
	for {
		// The update stops the Core, which ends ctx, so ctx needs one more look after
		// its end.
		last := ctx.Err() != nil
		// The process can write and end between two looks, so this look comes first.
		_, running, lookErr := processStart(process)
		update, err := s.readUpdate()
		if err != nil {
			return false, err
		}
		if update != nil && update.Process == process && update.Updated >= began {
			return true, nil
		}
		if lookErr == nil && !running {
			return false, nil
		}
		if last {
			return false, errors.Combine(
				errors.Mark(context.Cause(ctx), ErrUnconfirmed),
				lookErr,
			)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}
