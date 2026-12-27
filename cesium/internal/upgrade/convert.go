// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package upgrade converts a database of the old layout to the pointer log layout,
// undoes that, and counts and copies the stamps that no key uses.
package upgrade

import (
	"cmp"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/sync/errgroup"
)

// ConvertRoot reads the state of the old layout in the root of cfg, in segments of at
// most pointers pointers, and writes the channel file of each of its channels for
// database db. It syncs each old data file that the state names, SyncWidth files at a
// time. It changes no old file. It returns the state, and the old files and channel
// directories that it left unread.
func ConvertRoot(
	cfg *store.EngineConfig,
	progress func(done, total int) error,
	db uint64,
	pointers int,
) (*state.Snapshot, []store.UnreadFile, error) {
	intents, err := oldIntents(cfg)
	if err != nil {
		return nil, nil, err
	}
	plan, err := convert.Read(convert.Config{
		Instrumentation: cfg.Instrumentation,
		FS:              cfg.FS,
		Codec:           cfg.MetaCodec,
		Intents:         intents,
		Pointers:        pointers,
		Progress:        progress,
	})
	if err != nil {
		return nil, nil, err
	}
	var g errgroup.Group
	g.SetLimit(files.SyncWidth)
	for _, ch := range plan.Channels {
		g.Go(func() error {
			fs, err := cfg.FS.Sub(names.Dir(ch.Key))
			if err != nil {
				return err
			}
			return recovery.WriteChannelFile(fs, cfg.MetaCodec, db, ch)
		})
	}
	olds := set.New[string]()
	for _, ch := range plan.Snapshot.Channels {
		for seg := range ch.All() {
			olds.Add(names.Data(ch.Key, seg.ID, seg.File))
		}
	}
	for name := range olds {
		g.Go(func() error { return syncFile(convert.OldFS{FS: cfg.FS}, name) })
	}
	unread, err := unreadOf(cfg.FS, plan)
	if err = errors.Join(err, g.Wait()); err != nil {
		return nil, nil, err
	}
	return plan.Snapshot, unread, nil
}

// unreadOf returns the old files and channel directories of fs that plan holds no
// sample of, in the order of Identity.Unread. It leaves out a directory that holds no
// old channel: one of a deleted channel, an empty one, and one with only files of an
// undone pointer log layout.
func unreadOf(fs xfs.FS, plan *convert.Plan) ([]store.UnreadFile, error) {
	unread := make([]store.UnreadFile, 0, len(plan.Unread)+len(plan.Skipped))
	for _, f := range plan.Unread {
		unread = append(unread, store.UnreadFile{
			Channel:   f.Key,
			Name:      f.Name,
			TimeRange: f.TimeRange,
		})
	}
	for _, s := range plan.Skipped {
		if slices.Contains(plan.Snapshot.Intents, s.Key) {
			continue
		}
		dir := names.Dir(s.Key)
		infos, err := fs.List(dir)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(infos, func(info os.FileInfo) bool {
			return !names.IsUndone(info.Name())
		}) {
			unread = append(
				unread,
				store.UnreadFile{Channel: s.Key, Name: dir, Cause: s.Cause},
			)
		}
	}
	slices.SortStableFunc(unread, func(a, b store.UnreadFile) int {
		return cmp.Compare(a.Channel, b.Channel)
	})
	return unread, nil
}

// oldIntents returns the keys of the live delete intents of the old layout in the root
// of cfg, and writes nothing. It sends damaged batches to the error handler, as the old
// layout's Open does.
func oldIntents(cfg *store.EngineConfig) ([]channel.Key, error) {
	ok, err := cfg.FS.Exists(intentsFile)
	if err != nil || !ok {
		return nil, err
	}
	f, err := cfg.FS.Open(intentsFile, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	r, _, err := readIntents(f)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if r.corrupt > 0 {
		cfg.ErrorHandler(damagedIntentsError(r.corrupt))
	}
	return r.keys.Slice(), nil
}

// syncFile syncs the file name of fs. It opens the file to write, as some systems sync
// only such a file, and writes nothing.
func syncFile(fs xfs.FS, name string) error {
	f, err := fs.Open(name, os.O_RDWR)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
