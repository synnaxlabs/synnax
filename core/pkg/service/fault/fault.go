// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package fault raises a Core status for each storage error that the Core survives.
package fault

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// The status keys of the kinds of storage fault. A repeat of a kind updates its status
// in place. A channel fault key ends in the channel key. A part fault key ends in the
// part identity.
const (
	removeKey     = "storage_fault/remove"
	cleanKey      = "storage_fault/clean"
	deletesKey    = "storage_fault/deletes"
	metadataKey   = "storage_fault/metadata"
	takenBackKey  = "storage_fault/samples_taken_back"
	logSyncKey    = "storage_fault/log_sync"
	checkpointKey = "storage_fault/checkpoint"
	partKey       = "storage_fault/part"
	otherKey      = "storage_fault/other"
	// The keys of the warnings of a conversion.
	convertedKey  = "storage_fault/converted"
	unreadKey     = "storage_fault/unread"
	movedAsideKey = "storage_fault/moved_aside"
	// repairedKey starts the key of each repair of the storage log at a start.
	repairedKey = "storage_fault/repaired"
)

// retryInterval is the wait before Run raises again the statuses of a pass whose write
// failed.
const retryInterval = time.Second

// Config is the configuration of a Reporter.
type Config struct {
	// Instrumentation logs each error.
	alamos.Instrumentation
	// OnDiskFull gets true each time that the storage layer reports a full disk, and
	// false once the disk has room again. It must not block.
	//
	// [OPTIONAL] - Defaults to nil, which tells nobody.
	OnDiskFull func(full bool)
}

// Reporter raises a Core status for each storage error that the Core survives, with one
// status for each kind of fault, for each channel of a metadata, dropped samples, or
// taken back samples fault, for each part of a part fault, and for each repair. A
// repeat updates its status in place. Clear deletes the status of a fault that cleared.
// A Reporter logs each error and raises the statuses once Bind gives it the status
// service. It is safe for concurrent use.
type Reporter struct {
	cfg  Config
	wake chan struct{}
	mu   struct {
		sync.Mutex
		// pending holds the latest status of each key that Run has not raised.
		pending map[string]status.Status[any]
		// cleared holds the keys of the statuses that Run has not deleted.
		cleared  set.Set[string]
		db       *gorp.DB
		statuses *status.Service
	}
}

// New returns a Reporter of cfg.
func New(cfg Config) *Reporter {
	r := &Reporter{cfg: cfg, wake: make(chan struct{}, 1)}
	r.mu.pending = make(map[string]status.Status[any])
	r.mu.cleared = make(set.Set[string])
	return r
}

// Handle logs err and queues its status for Run, with one status for each channel of a
// join of channel errors, such as the samples that one drop takes from several
// channels. The status of a channel that several members name, such as two segments
// that one failed sync takes back, names each of them. It never blocks, so it can be
// the error handler of the storage layer.
func (r *Reporter) Handle(err error) {
	statuses := buildEach(channelMembers(err))
	if statuses[0].Key == diskFullKey {
		r.tellDiskFull(true)
	}
	if statuses[0].Variant == status.VariantWarning {
		r.cfg.L.Warn("raised a storage warning", zap.Error(err))
	} else {
		r.cfg.L.Error("survived a storage fault", zap.Error(err))
	}
	r.mu.Lock()
	for _, st := range statuses {
		r.mu.pending[st.Key] = st
		r.mu.cleared.Remove(st.Key)
	}
	r.mu.Unlock()
	r.signal()
}

// channelMembers returns the members of err when err is a join whose every member is a
// channel error, and err alone otherwise.
func channelMembers(err error) []error {
	members := errors.UnwrapMulti(err)
	if members == nil {
		return []error{err}
	}
	for _, member := range members {
		if _, ok := errors.AsType[cesium.ChannelError](member); !ok {
			return []error{err}
		}
	}
	return members
}

// buildEach returns one status for each status key of members, in the order of their
// first member. It builds the status of a key from the join of its members.
func buildEach(members []error) []status.Status[any] {
	var (
		keys   []string
		groups = make(map[string][]error, len(members))
	)
	for _, member := range members {
		key := build(member).Key
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], member)
	}
	statuses := make([]status.Status[any], len(keys))
	for i, key := range keys {
		statuses[i] = build(errors.Join(groups[key]...))
	}
	return statuses
}

// Clear queues for Run the delete of the status of the kind of fault that marker names,
// such as cesium.ErrCheckpointFailed, which cleared. It deletes nothing for a marker of
// no known kind. It never blocks, so it can be the clear handler of the storage layer.
func (r *Reporter) Clear(marker error) {
	key := build(marker).Key
	if key == otherKey {
		r.cfg.L.DPanic("cleared a storage fault of no known kind", zap.Error(marker))
		return
	}
	if key == diskFullKey {
		r.tellDiskFull(false)
	}
	// The clear at the first checkpoint of a start can come with no fault before it.
	r.cfg.L.Info(
		"clearing the status of a storage fault, if one is raised",
		zap.String("status", key),
	)
	r.mu.Lock()
	delete(r.mu.pending, key)
	r.mu.cleared.Add(key)
	r.mu.Unlock()
	r.signal()
}

func (r *Reporter) tellDiskFull(full bool) {
	if r.cfg.OnDiskFull != nil {
		r.cfg.OnDiskFull(full)
	}
}

// Bind gives r the status service that it raises statuses through in db. Call it once,
// when the service layer opens.
func (r *Reporter) Bind(db *gorp.DB, statuses *status.Service) {
	r.mu.Lock()
	r.mu.db, r.mu.statuses = db, statuses
	r.mu.Unlock()
	r.signal()
}

func (r *Reporter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run raises the status of each queued error and deletes each cleared status once r is
// bound, until ctx ends. Storage reports a failed removal, a failed clean, damaged
// deletes, a skipped channel, an undo that loses telemetry, and files that an undo
// moved aside again at each open while they last, so in its first pass after Bind, Run
// also deletes each status of those kinds that this start did not report. A status of
// any other kind stays until Clear, as for a failed checkpoint, or until a person
// deletes it, as for dropped samples, a repair, or old files that a conversion left
// unread. A pass whose write fails keeps its work and runs again after retryInterval.
// It returns nil when ctx ends.
func (r *Reporter) Run(ctx context.Context) error {
	var (
		cleared bool
		retry   <-chan time.Time
	)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		case <-retry:
		}
		retry = nil
		r.mu.Lock()
		db, statuses := r.mu.db, r.mu.statuses
		pending, gone := r.mu.pending, r.mu.cleared
		if statuses != nil {
			r.mu.pending = make(map[string]status.Status[any], len(pending))
			r.mu.cleared = make(set.Set[string])
		}
		r.mu.Unlock()
		if statuses == nil {
			continue
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			w := statuses.NewWriter(tx)
			ended := !cleared || gone.Contains(diskFullKey)
			shown, err := trackDiskFull(ctx, tx, w, pending, ended)
			if err != nil {
				return err
			}
			if !cleared {
				if err := clearStale(ctx, tx, w, pending); err != nil {
					return err
				}
			}
			if len(gone) > 0 {
				if err := w.Delete(ctx, gone.Slice()...); err != nil {
					return err
				}
			}
			if err := keepStarts(ctx, tx, pending); err != nil {
				return err
			}
			return raise(ctx, w, pending, shown)
		}); err != nil {
			r.cfg.L.Error(
				"failed to raise the statuses of storage faults",
				zap.Error(err),
			)
			r.requeue(pending, gone)
			retry = time.After(retryInterval)
			continue
		}
		cleared = true
	}
}

// keepStarts gives each lasting fault in pending that shows already the time of its
// stored status, so the time says since when the fault lasts. Storage reports such a
// fault again and again: at each open, at each log switch, or each time that a low disk
// has fewer days left.
func keepStarts(
	ctx context.Context,
	tx gorp.Tx,
	pending map[string]status.Status[any],
) error {
	keys := lo.Filter(lo.Keys(pending), func(key string, _ int) bool {
		// trackDiskFull keeps the start of a full disk, which can also move back.
		return key != diskFullKey && isLasting(key)
	})
	if len(keys) == 0 {
		return nil
	}
	var shown []status.Status[any]
	if err := gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &shown).
		Where(gorp.MatchKeys[status.Key, *status.Status[any]](keys...)).
		SkipMissingKeys().
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, was := range shown {
		st := pending[was.Key]
		st.Time = was.Time
		pending[was.Key] = st
	}
	return nil
}

// raise writes the statuses in pending through w. When fullShown is true, a status of
// the full disk shows already, so raise leaves it out.
func raise(
	ctx context.Context,
	w status.Writer,
	pending map[string]status.Status[any],
	fullShown bool,
) error {
	for _, st := range pending {
		if fullShown && st.Key == diskFullKey {
			continue
		}
		if err := w.Set(ctx, &st); err != nil {
			return err
		}
	}
	return nil
}

// requeue puts the statuses and the cleared keys of a pass whose write failed back for
// the next pass, under any newer status or clear of the same key.
func (r *Reporter) requeue(
	pending map[string]status.Status[any],
	cleared set.Set[string],
) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, st := range pending {
		_, newer := r.mu.pending[key]
		if !newer && !r.mu.cleared.Contains(key) {
			r.mu.pending[key] = st
		}
	}
	for key := range cleared {
		if _, newer := r.mu.pending[key]; !newer {
			r.mu.cleared.Add(key)
		}
	}
}

// clearStale deletes each storage fault status that pending does not hold.
func clearStale(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
	pending map[string]status.Status[any],
) error {
	var raised []status.Status[any]
	if err := gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &raised).
		Exec(ctx, tx); err != nil {
		return err
	}
	var stale []status.Key
	for _, st := range raised {
		if _, ok := pending[st.Key]; !ok && isCondition(st.Key) {
			stale = append(stale, st.Key)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return w.Delete(ctx, stale...)
}

// build returns the status of err, with the key and message of its kind.
func build(err error) status.Status[any] {
	st := status.Status[any]{
		Key:         otherKey,
		Variant:     status.VariantError,
		Message:     "Storage fault",
		Description: stringer.Sentences(err.Error()),
		Time:        telem.Now(),
	}
	if repaired, ok := errors.AsType[storage.RepairedError](err); ok {
		st.Key, st.Variant = repairedKeyOf(repaired.Report), status.VariantWarning
		st.Message = "Repaired damaged telemetry files"
		st.Description = repairedDescription(repaired.Report)
		return st
	}
	if !describeDisk(&st, err) && !describeUpkeep(&st, err) &&
		!describeSamples(&st, err) {
		describeConversion(&st, err)
	}
	return st
}

// describeDisk makes st the status of err when err is about the free space of the disk,
// and reports whether it is.
func describeDisk(st *status.Status[any], err error) bool {
	switch {
	case errors.Is(err, storage.ErrDiskFull):
		st.Key, st.Message = diskFullKey, "Data is not being saved"
		st.Description = diskFullDescription
		if full, ok := errors.AsType[storage.DiskFullError](err); ok {
			st.Time = full.Since
		}
	case errors.Is(err, storage.ErrDiskLow):
		st.Key, st.Variant = diskLowKey, status.VariantWarning
		st.Message, st.Description = "Disk almost full", diskLowDescription(err)
	default:
		return false
	}
	return true
}

// describeUpkeep makes st the status of err when err is about a delete, a clean, or a
// checkpoint of the storage, and reports whether it is.
func describeUpkeep(st *status.Status[any], err error) bool {
	switch {
	case errors.Is(err, cesium.ErrRemoveFailed):
		st.Key, st.Message = removeKey, "Failed to delete the data of deleted channels"
	case errors.Is(err, cesium.ErrCleanFailed):
		st.Key, st.Message = cleanKey, "Failed to clean unused storage files"
		st.Description = fmt.Sprintf(
			"Storage failed to clean the files, or the ends of files, that hold no "+
				"data. They can take disk space until a later start, or for old logs "+
				"a later log switch, cleans them. This status clears at the next "+
				"start that does not report the fault. %s",
			stringer.Sentence(err.Error()),
		)
	case errors.Is(err, cesium.ErrDeletesDamaged):
		st.Key, st.Message = deletesKey, "Found damaged channel deletes"
	case errors.Is(err, cesium.ErrCheckpointFailed):
		st.Key, st.Message = checkpointKey, "Checkpointing stopped"
		st.Description = fmt.Sprintf(
			"Storage failed to write a checkpoint of its log. Writes and reads go "+
				"on, and the logs grow. Once the store holds 16 logs, the log stops "+
				"switching, and writes fail when that last log fills. Check the free "+
				"space and the health of the disk that holds the storage directory. "+
				"A later checkpoint that succeeds clears this status. %s",
			stringer.Sentence(err.Error()),
		)
	default:
		return false
	}
	return true
}

// describeSamples makes st the status of err when err is about samples or channels that
// the storage lost or cannot read, or writes that it failed, and reports whether it is.
func describeSamples(st *status.Status[any], err error) bool {
	switch {
	case errors.Is(err, cesium.ErrSamplesTakenBack):
		// A take back after a failed log sync also matches ErrLogSyncFailed, so this
		// case comes first and the status names each channel.
		key := channelKey(err)
		st.Key = takenBackKey + "/" + key
		st.Message = "Lost committed samples after a failed sync"
		st.Description = fmt.Sprintf(
			"A sync of the storage failed, so storage removed samples of channel %s "+
				"that a writer committed. Reads before the failure may have returned "+
				"them. Check the free space and the health of the disk that holds the "+
				"storage directory, then delete this status. %s",
			key,
			stringer.Sentence(err.Error()),
		)
	case errors.Is(err, cesium.ErrLogSyncFailed):
		st.Key, st.Message = logSyncKey, "Failed to sync the storage log"
		st.Description = fmt.Sprintf(
			"Storage failed to sync its log. From then until the next restart of the "+
				"Core, each write failed. Fix the storage, then restart the Core if it "+
				"has not restarted since. %s",
			stringer.Sentence(err.Error()),
		)
	case errors.Is(err, cesium.ErrPartReadFailed):
		partErr, _ := errors.AsType[cesium.PartError](err)
		id := strconv.FormatUint(partErr.ID, 10)
		st.Key = partKey + "/" + id
		st.Message = "Failed to read a storage part"
		st.Description = fmt.Sprintf(
			"The Core works, but storage could not read part %s of its checkpoints, "+
				"which holds samples from %s to %s. A read of a channel with samples "+
				"in or around the part can fail, whatever its time range. The samples "+
				"stay on disk. Each log switch tries the part again, and keeps the "+
				"deletes of its samples until a read passes. Check the disk. If the "+
				"part stays bad, stop the Core and run `synnax repair`: it keeps each "+
				"record of the part that reads, sets the part aside with the segment "+
				"files of the records that do not, keeps their bytes, and lists the "+
				"channels that can lack samples. This status stays until you delete "+
				"it. %s",
			id,
			partErr.TimeRange.Start,
			partErr.TimeRange.End,
			stringer.Sentence(err.Error()),
		)
	case errors.Is(err, cesium.ErrMetaInvalid):
		// Cesium names the channel of each directory that it skips.
		key := channelKey(err)
		st.Key = metadataKey + "/" + key
		st.Message = "Skipped a channel whose metadata or index is invalid"
		st.Description = fmt.Sprintf(
			"Storage skipped the directory of channel %s, whose metadata file is "+
				"missing or invalid, or whose index cannot load. Its files stay. A "+
				"crash during a channel create can leave such a directory. %s",
			key,
			stringer.Sentence(err.Error()),
		)
	default:
		return false
	}
	return true
}

// describeConversion makes st the status of err when err is about the conversion of the
// telemetry files to a new storage layout.
func describeConversion(st *status.Status[any], err error) {
	switch {
	case errors.Is(err, storage.ErrConverted):
		st.Key, st.Variant = convertedKey, status.VariantWarning
		st.Message = "An undo loses the telemetry of the new storage layout"
		st.Description = "An update converted the telemetry files to a new storage " +
			"layout. The next undo goes back to the old files, so it loses the " +
			"telemetry written after that update, and keeps the new files with the " +
			"suffix .undone. This status clears after the next update."
	case errors.Is(err, storage.ErrUnread):
		st.Key, st.Variant = unreadKey, status.VariantWarning
		st.Message = "Skipped old telemetry files that could not be read"
		st.Description = fmt.Sprintf(
			"The conversion could not read some old telemetry files, so their "+
				"samples are not in the new storage layout. Keep the files to read "+
				"them with the Core version that wrote them, or delete them by hand "+
				"once you no longer need that telemetry, then delete this status. %s",
			stringer.Sentence(err.Error()),
		)
	case errors.Is(err, storage.ErrMovedAside):
		st.Key, st.Variant = movedAsideKey, status.VariantWarning
		st.Message = "Found telemetry files that an undo moved aside"
		st.Description = fmt.Sprintf(
			"An undo of an update that converted the telemetry files moved the files "+
				"of the new storage layout aside, and no Core reads them. They hold the "+
				"telemetry written between that update and its undo. Once you no "+
				"longer need that telemetry, delete them by hand from the Cesium "+
				"directory and from each channel directory in it. This status clears "+
				"once they are gone. %s",
			stringer.Sentence(err.Error()),
		)
	}
}

// isCondition reports whether key is the status of a fault that storage reports again
// at each open while it lasts.
func isCondition(key string) bool {
	return key == removeKey ||
		key == cleanKey ||
		key == deletesKey ||
		key == convertedKey ||
		key == movedAsideKey ||
		key == diskFullKey ||
		key == diskLowKey ||
		strings.HasPrefix(key, metadataKey+"/")
}

// isLasting reports whether key is the status of a fault that storage reports again
// while it lasts. Each other status is of one event, such as samples that storage lost.
func isLasting(key string) bool {
	return isCondition(key) ||
		key == checkpointKey ||
		strings.HasPrefix(key, partKey+"/")
}

// channelKey returns the key of the channel that Cesium names in err.
func channelKey(err error) string {
	chErr, _ := errors.AsType[cesium.ChannelError](err)
	return strconv.FormatUint(uint64(chErr.Key), 10)
}
