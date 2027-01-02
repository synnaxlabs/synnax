// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"cmp"
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

var (
	// ErrDiskFull is the error of a write that found no room for telemetry. The write
	// stored and streamed nothing. LayerConfig.ErrorHandler gets it in a DiskFullError
	// when saving stops, and LayerConfig.ClearHandler when saving starts again. It is
	// also the error of a backup that the disk has no room for.
	ErrDiskFull = errors.New("the disk is full: no space left on device")
	// ErrDiskLow marks a disk that fills soon. LayerConfig.ErrorHandler gets it in a
	// DiskLowError, and LayerConfig.ClearHandler when the disk has room again.
	ErrDiskLow = errors.New("the disk is almost full")
)

// DiskFullError reports that the disk has no room for telemetry. It wraps ErrDiskFull.
type DiskFullError struct {
	// Since is the time at which saving stopped, or the start of the Core if the disk
	// was full then.
	Since telem.TimeStamp
}

func (e DiskFullError) Error() string {
	return fmt.Sprintf("%s since %s", ErrDiskFull, e.Since)
}

func (DiskFullError) Unwrap() error { return ErrDiskFull }

// DiskLowError reports that the disk fills soon. It wraps ErrDiskLow.
type DiskLowError struct {
	// Days is the number of whole days until the disk is full at the rate of the last
	// forecast. It can be low: a rise of one day keeps the last report, and a larger
	// rise counts only once it held for an hour.
	Days int
}

func (e DiskLowError) Error() string {
	return fmt.Sprintf("%s: %d days left at the current rate", ErrDiskLow, e.Days)
}

func (DiskLowError) Unwrap() error { return ErrDiskLow }

// backupRoomError reports that the disk has no room for a backup. It wraps ErrDiskFull,
// but the disk can still have room for telemetry.
type backupRoomError struct{ needed, available uint64 }

func (e backupRoomError) Error() string {
	const megabyte = uint64(telem.Megabyte)
	return fmt.Sprintf(
		"a backup needs %d MB of free space, and the disk of the Core has %d MB",
		(e.needed+megabyte-1)/megabyte,
		e.available/megabyte,
	)
}

func (backupRoomError) Unwrap() error { return ErrDiskFull }

// DiskSpace is the space of the disk that holds the telemetry.
type DiskSpace struct {
	// Size is the size of the disk.
	Size telem.Size
	// Free is the space that the Core can still use.
	Free telem.Size
	// Reserve is the free space at which saving stops. With zero it never stops.
	Reserve telem.Size
	// FullIn is how long until Free reaches Reserve, by how Free fell before: at most
	// four times as long as that fall, and at most 7 days. It is zero on a full disk,
	// and nil with a Reserve of zero or when Free does not fall steadily or fast enough
	// to tell.
	FullIn *telem.TimeSpan
}

// backgroundReserves is how many times the reserve a write that nobody waits for leaves
// free.
const backgroundReserves = 2

// HasBackgroundRoom reports whether the disk has room for a write that nobody waits
// for: more free space than twice the reserve, so that what a recording saves at the
// same time does not bring the disk to the reserve.
func (s DiskSpace) HasBackgroundRoom() bool {
	return s.Free > backgroundReserves*s.Reserve
}

const diskFullType = "sy.storage.full"

// ErrorProvider encodes and decodes ErrDiskFull for an errors.Codec, so a client can
// tell a write to try again later from a write that can never pass. A "no space left"
// error of the operating system encodes as ErrDiskFull too.
func ErrorProvider() errors.Provider {
	return errors.Provider{
		Encode: func(_ *errors.Codec, err error) (errors.Payload, bool) {
			if !errors.CheapIs(err, ErrDiskFull) && !vfs.IsNoSpaceError(err) {
				return errors.Payload{}, false
			}
			return errors.Payload{
				Type: diskFullType,
				Data: err.Error(),
			}, true
		},
		Decode: func(_ *errors.Codec, p errors.Payload) (error, bool) {
			if p.Type != diskFullType {
				return nil, false
			}
			return decodedDiskFull{msg: p.Data}, true
		},
	}
}

// decodedDiskFull is an ErrDiskFull that keeps the message of the encoded error.
type decodedDiskFull struct{ msg string }

func (e decodedDiskFull) Error() string { return e.msg }

func (decodedDiskFull) Unwrap() error { return ErrDiskFull }

const (
	// maxDiskReserve and diskReserveShare set the default reserve: the smaller of 1 GB
	// and 1/20 of the disk.
	maxDiskReserve   = 1_000_000_000
	diskReserveShare = 20
	diskReadInterval = time.Second
	// diskReportInterval is the time between two reports of a disk that stays full, so
	// a status that a person deletes comes back.
	diskReportInterval = time.Minute
	// diskLowHold sets how long a DiskLowError stays after the last forecast: this many
	// times the longest fall behind it, and at most maxDiskLowHold, so a pause at night
	// does not end and repeat it.
	diskLowHold    = 2
	maxDiskLowHold = 24 * time.Hour
	// diskLowLonger is how long a longer time must hold before a DiskLowError tells it
	// or ends by it, so a cleanup each hour does not repeat the report.
	diskLowLonger = time.Hour
)

// disk watches the free space of the disk that holds the telemetry.
type disk struct {
	ins     alamos.Instrumentation
	fs      vfs.FS
	dir     string
	clock   xtime.Clock
	reserve uint64
	onError func(error)
	onClear func(error)
	full    atomic.Bool
	// space is the newest reading.
	space    atomic.Pointer[DiskSpace]
	since    time.Time
	reported time.Time
	forecast diskForecast
	// lowDays is the DiskLowError.Days of the last report, or -1 for none.
	lowDays int
	// lowRate is the bytes a nanosecond that the last forecast gave. With no later one,
	// the report goes on by it until lowUntil.
	lowRate  float64
	lowUntil time.Time
	// longerSince is the time since which each reading gives at least two days more
	// than
	// the report, or zero.
	longerSince time.Time
}

// diskReserve returns the free space of a disk with usage at which saving stops: set,
// or the default when set is nil.
func diskReserve(set *telem.Size, usage vfs.DiskUsage) uint64 {
	if set != nil {
		return uint64(*set)
	}
	return min(maxDiskReserve, usage.TotalBytes/diskReserveShare)
}

// backgroundReserve returns the free space of a disk with usage that a write nobody
// waits for leaves: twice the reserve, so that what a recording saves at the same time
// does not bring the disk to the reserve, where saving stops.
func backgroundReserve(set *telem.Size, usage vfs.DiskUsage) uint64 {
	return backgroundReserves * diskReserve(set, usage)
}

// checkRoom returns an error that wraps ErrDiskFull when size more bytes would take the
// disk that holds dir below what reserve returns: diskReserve or backgroundReserve. A
// file system that has no disk has room.
func checkRoom(
	cfg LayerConfig,
	fs vfs.FS,
	dir string,
	reserve func(*telem.Size, vfs.DiskUsage) uint64,
	size uint64,
) error {
	usage, err := fs.GetDiskUsage(dir)
	if errors.Is(err, vfs.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	needed := reserve(cfg.DiskReserve, usage) + size
	if usage.AvailBytes < needed {
		return backupRoomError{needed: needed, available: usage.AvailBytes}
	}
	return nil
}

// copyRoom returns the space of the disk that holds dir that the background copies of
// telemetry may use, which compress it or replace old files: the free space above
// backgroundReserve. It is negative with less free space than that, and 0 when the read
// of the free space fails.
func copyRoom(cfg LayerConfig, fs vfs.FS, dir string) telem.Size {
	usage, err := fs.GetDiskUsage(dir)
	if err != nil {
		cfg.L.Warn("cannot read the free space of the disk, so stored telemetry waits "+
			"for its compression", zap.Error(err))
		return 0
	}
	reserve := telem.Size(backgroundReserve(cfg.DiskReserve, usage))
	return telem.Size(usage.AvailBytes) - reserve
}

// openDisk returns a watch of the disk that holds dir, after its first reading. It
// returns nil for a file system that has no disk.
func openDisk(cfg LayerConfig, fs vfs.FS, dir string) *disk {
	if *cfg.InMemory {
		return nil
	}
	usage, err := fs.GetDiskUsage(dir)
	if err != nil {
		cfg.L.Warn("cannot read the free space of the disk, so the Core does not stop "+
			"saving before the disk is full", zap.Error(err))
		return nil
	}
	d := &disk{
		ins:     cfg.Instrumentation,
		fs:      fs,
		dir:     dir,
		clock:   cmp.Or(cfg.Clock, xtime.Real),
		reserve: diskReserve(cfg.DiskReserve, usage),
		onError: cfg.ErrorHandler,
		onClear: cfg.ClearHandler,
		lowDays: -1,
	}
	if d.onError == nil {
		d.onError = func(err error) { d.ins.L.Error("storage fault", zap.Error(err)) }
	}
	if d.onClear == nil {
		d.onClear = func(error) {}
	}
	d.update(usage)
	return d
}

// run reads the free space on an interval until ctx ends.
func (d *disk) run(ctx context.Context) error {
	due := make(chan struct{}, 1)
	failed := false
	for {
		timer := d.clock.RunAt(
			d.clock.Now().Add(diskReadInterval),
			func() { due <- struct{}{} },
		)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-due:
		}
		usage, err := d.fs.GetDiskUsage(d.dir)
		if err != nil {
			// The last state stays: one failed read does not tell that room came or
			// went.
			if !failed {
				d.ins.L.Error(
					"failed to read the free space of the disk",
					zap.Error(err),
				)
			}
			failed = true
			continue
		}
		failed = false
		d.update(usage)
	}
}

// update applies a reading of the space of the disk.
func (d *disk) update(usage vfs.DiskUsage) {
	free := usage.AvailBytes
	space := &DiskSpace{
		Size:    telem.Size(usage.TotalBytes),
		Free:    telem.Size(free),
		Reserve: telem.Size(d.reserve),
	}
	if last := d.space.Load(); last != nil {
		space.FullIn = last.FullIn
	}
	defer d.space.Store(space)
	if d.reserve == 0 {
		return
	}
	now := d.clock.Now()
	full := d.full.Load()
	switch {
	case !full && free <= d.reserve:
		d.since, d.reported = now, now
		d.full.Store(true)
		space.FullIn = new(telem.TimeSpan(0))
		d.clearLow()
		d.onError(DiskFullError{Since: telem.NewTimeStamp(now)})
	// The extra quarter keeps a disk at the reserve from switching on each reading.
	case full && free > d.reserve+d.reserve/4:
		d.forecast, space.FullIn = diskForecast{}, nil
		d.full.Store(false)
		d.onClear(ErrDiskFull)
	case full && now.Sub(d.reported) >= diskReportInterval:
		d.reported = now
		d.onError(DiskFullError{Since: telem.NewTimeStamp(d.since)})
	case !full:
		d.updateLow(diskReading{at: now, free: free}, space)
	}
}

// updateLow reports a disk that fills soon, and sets the FullIn of space.
func (d *disk) updateLow(r diskReading, space *DiskSpace) {
	if !d.forecast.add(r) {
		return
	}
	left, over, ok := d.forecast.fullIn(d.reserve)
	room := float64(r.free - d.reserve)
	space.FullIn = nil
	if ok {
		space.FullIn = new(telem.TimeSpan(left))
		d.lowRate = room / float64(left)
		d.lowUntil = r.at.Add(min(diskLowHold*over, maxDiskLowHold))
	} else if d.lowDays < 0 || !r.at.Before(d.lowUntil) {
		d.clearLow()
		return
	}
	d.reportLow(r.at, int(room/d.lowRate/float64(24*time.Hour)))
}

// reportLow reports that the disk is full in days: fewer days at once, and more days,
// or the end of the report, when they held for diskLowLonger.
func (d *disk) reportLow(now time.Time, days int) {
	if d.lowDays >= 0 && days > d.lowDays+1 {
		if d.longerSince.IsZero() {
			d.longerSince = now
		}
		if now.Sub(d.longerSince) < diskLowLonger {
			return
		}
		if days >= int(maxForecast/(24*time.Hour)) {
			d.clearLow()
			return
		}
	}
	d.longerSince = time.Time{}
	// One day more is not news: an uneven rate moves the count back and forth.
	if d.lowDays >= 0 && (days == d.lowDays || days == d.lowDays+1) {
		return
	}
	d.lowDays = days
	d.onError(DiskLowError{Days: days})
}

func (d *disk) clearLow() {
	if d.lowDays < 0 {
		return
	}
	d.lowDays = -1
	d.onClear(ErrDiskLow)
}
