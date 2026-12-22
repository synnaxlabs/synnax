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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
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
	tornKey       = "storage_fault/torn"
	droppedKey    = "storage_fault/samples_dropped"
	takenBackKey  = "storage_fault/samples_taken_back"
	missingKey    = "storage_fault/missing_file"
	placeKey      = "storage_fault/place"
	truncateKey   = "storage_fault/truncate"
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
}

// Reporter raises a Core status for each storage error that the Core survives, with one
// status for each kind of fault, for each channel of a metadata, torn, dropped samples,
// taken back samples, missing file, place, or truncate fault, for each part of a part
// fault, and for each repair. A repeat updates its status in place. Clear deletes the
// status of a fault that cleared. A Reporter logs each error and raises the statuses
// once Bind gives it the status service. It is safe for concurrent use.
type Reporter struct {
	ins  alamos.Instrumentation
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
	r := &Reporter{ins: cfg.Instrumentation, wake: make(chan struct{}, 1)}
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
	if statuses[0].Variant == status.VariantWarning {
		r.ins.L.Warn("raised a storage warning", zap.Error(err))
	} else {
		r.ins.L.Error("survived a storage fault", zap.Error(err))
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
		r.ins.L.DPanic("cleared a storage fault of no known kind", zap.Error(marker))
		return
	}
	// The clear at the first checkpoint of a start can come with no fault before it.
	r.ins.L.Info(
		"clearing the status of a storage fault, if one is raised",
		zap.String("status", key),
	)
	r.mu.Lock()
	delete(r.mu.pending, key)
	r.mu.cleared.Add(key)
	r.mu.Unlock()
	r.signal()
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
// deletes, a skipped channel, a failed place, a failed truncation, an undo that loses
// telemetry, and files that an undo moved aside again at each open while they last, so
// in its first pass after Bind, Run also deletes each status of those kinds that this
// start did not report. A status of any other kind stays until Clear, as for a failed
// checkpoint, or until a person deletes it, as for torn domains, dropped samples, a
// missing file, a repair, or old files that a conversion left unread. A pass whose
// write fails keeps its work and runs again after retryInterval. It returns nil when
// ctx ends.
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
			for _, st := range pending {
				if err := w.Set(ctx, &st); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			r.ins.L.Error(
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
		Description: err.Error(),
		Time:        telem.Now(),
	}
	if repaired, ok := errors.AsType[storage.RepairedError](err); ok {
		st.Key, st.Variant = repairedKeyOf(repaired.Report), status.VariantWarning
		st.Message = "Repaired damaged telemetry files"
		st.Description = repairedDescription(repaired.Report)
		return st
	}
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
			err.Error(),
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
			err.Error(),
		)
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
			err.Error(),
		)
	case errors.Is(err, cesium.ErrLogSyncFailed):
		st.Key, st.Message = logSyncKey, "Failed to sync the storage log"
		st.Description = fmt.Sprintf(
			"Storage failed to sync its log. From then until the next restart of the "+
				"Core, each write failed. Fix the storage, then restart the Core if it "+
				"has not restarted since. %s",
			err.Error(),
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
			err.Error(),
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
			err.Error(),
		)
	case errors.Is(err, cesium.ErrTornDomains):
		key := channelKey(err)
		st.Key = tornKey + "/" + key
		st.Message = "Dropped data that a crash left incomplete"
		st.Description = fmt.Sprintf(
			"Storage opened channel %s without the data of the writes that a crash "+
				"left incomplete. %s",
			key,
			err.Error(),
		)
	case errors.Is(err, cesium.ErrSamplesDropped):
		key := channelKey(err)
		st.Key = droppedKey + "/" + key
		st.Message = "Dropped samples that have no timestamps"
		st.Description = fmt.Sprintf(
			"A writer committed samples of channel %s that its index channel has no "+
				"timestamps for, so storage did not keep them. A writer that closes, "+
				"hands off the channel, or takes the index before the index writes "+
				"those timestamps drops them. Writes go on. Check the writers of the "+
				"channel and its index, then delete this status. %s",
			key,
			err.Error(),
		)
	case errors.Is(err, cesium.ErrFileMissing):
		key := channelKey(err)
		st.Key = missingKey + "/" + key
		st.Message = "Data file missing"
		st.Description = fmt.Sprintf(
			"Storage has no file for a part of the data of channel %s, so reads of "+
				"the time ranges below fail. Stop the Core and put each file back "+
				"from a backup made after the last delete on this channel, or "+
				"delete those time ranges. If a file went missing while the Core "+
				"ran, also restart the Core, as new writes can still need that "+
				"file. Then delete this status, which does not clear by itself. %s",
			key,
			err.Error(),
		)
	case errors.Is(err, cesium.ErrPlaceFailed):
		key := channelKey(err)
		st.Key = placeKey + "/" + key
		st.Message = "Failed to recover data that an old delete hid"
		st.Description = fmt.Sprintf(
			"Synnax v0.62.0 could lose the time range of data next to the data that "+
				"a person deleted. Storage failed to read such data of channel %s, "+
				"or to save its time range, and tries again at each start. Until "+
				"then, reads can leave that data out. Fix the storage, then restart "+
				"the Core. %s",
			key,
			err.Error(),
		)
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
			err.Error(),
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
			err.Error(),
		)
	case errors.Is(err, cesium.ErrTruncateFailed):
		key := channelKey(err)
		st.Key = truncateKey + "/" + key
		st.Message = "Failed to truncate a channel to its index"
		st.Description = fmt.Sprintf(
			"Storage could not cut channel %s to the samples that its index has "+
				"timestamps for, and tries again at each start. A crash between the "+
				"saves of a channel and its index can leave such samples. %s",
			key,
			err.Error(),
		)
	}
	return st
}

// isCondition reports whether key is the status of a fault that storage reports again
// at each open while it lasts.
func isCondition(key string) bool {
	return key == removeKey ||
		key == cleanKey ||
		key == deletesKey ||
		key == convertedKey ||
		key == movedAsideKey ||
		strings.HasPrefix(key, metadataKey+"/") ||
		strings.HasPrefix(key, placeKey+"/") ||
		strings.HasPrefix(key, truncateKey+"/")
}

// channelKey returns the key of the channel that Cesium names in err.
func channelKey(err error) string {
	chErr, _ := errors.AsType[cesium.ChannelError](err)
	return strconv.FormatUint(uint64(chErr.Key), 10)
}
