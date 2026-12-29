// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"archive/tar"
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

const (
	// headName is the name of the first entry of a Stream.
	headName = "data.json"
	// headLimit is the most that the first entry of a Stream can hold.
	headLimit = 4 * telem.Megabyte
)

// ErrIncomplete is returned when the content of a Stream is not what its first entry
// says.
var ErrIncomplete = errors.New("the data did not arrive as it was sent")

// Extent is how much a data directory holds, without its lock files.
type Extent struct {
	Files int        `json:"files"`
	Size  telem.Size `json:"size"`
}

// Measure returns the extent of the data directory dir. While a Core works on it, the
// result can miss what the Core changes. Measure returns validate.ErrValidation when
// the data holds a link or a special file.
func Measure(dir string) (_ Extent, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Extent{}, err
	}
	defer func() { err = errors.Combine(err, root.Close()) }()
	data, err := scan(root)
	return data.extent(), err
}

func (c contents) extent() Extent { return Extent{Files: len(c.files), Size: c.size} }

// Source is a data directory that no Core works on. It keeps each Core away from the
// data until it closes.
type Source struct {
	root *os.Root
	data contents
	// locks are what a Core of any version needs to open the data.
	locks []io.Closer
}

// OpenSource locks the data directory dir. The caller must close the result. OpenSource
// returns an error that matches ErrLocked while a Core works on the data, and
// validate.ErrValidation when the data holds a link or a special file.
func OpenSource(dir string) (_ *Source, err error) {
	s := &Source{}
	defer func() {
		if err != nil {
			err = errors.Combine(err, s.Close())
		}
	}()
	if s.root, err = os.OpenRoot(dir); err != nil {
		return nil, err
	}
	// Each Core locks its key-value store. Only later ones also lock the directory, and
	// the data of the others must not get a new file.
	dirs := []string{filepath.Join(dir, kvDir)}
	if _, err = s.root.Lstat(lockFile); err == nil {
		dirs = append(dirs, dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, locked := range dirs {
		lock, err := acquireLock(locked, vfs.Default)
		if err != nil {
			return nil, err
		}
		s.locks = append(s.locks, lock)
	}
	if s.data, err = scan(s.root); err != nil {
		return nil, err
	}
	return s, nil
}

// Extent returns how much the data directory holds.
func (s *Source) Extent() Extent { return s.data.extent() }

// Close lets a Core open the data again.
func (s *Source) Close() error {
	var err error
	for _, lock := range s.locks {
		err = errors.Join(err, lock.Close())
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
	}
	return err
}

// streamHead is the first entry of a Stream.
type streamHead struct {
	Note jsontext.Value `json:"note,omitzero"`
	Extent
}

// Send writes the data to w in the form that OpenStream reads, with a note for the
// reader. The note is JSON of at most 3 MB, or nil for none.
func (s *Source) Send(ctx context.Context, w io.Writer, note jsontext.Value) error {
	head, err := json.Marshal(streamHead{Extent: s.Extent(), Note: note})
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	if err = tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     headName,
		Mode:     0o600,
		Size:     int64(len(head)),
	}); err != nil {
		return err
	}
	if _, err = tw.Write(head); err != nil {
		return err
	}
	for _, dir := range s.data.dirs {
		if err = writeDir(tw, dir.name); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.data.files)) {
		if err = ctx.Err(); err != nil {
			return err
		}
		f, err := s.root.Open(name)
		if err != nil {
			return err
		}
		if err = writeFile(tw, name, f); err != nil {
			return errors.Wrapf(err, "failed to send %s", name)
		}
	}
	return tw.Close()
}

// Stream is the data of a Source on its way to another directory.
type Stream struct {
	tr   *tar.Reader
	head streamHead
}

// OpenStream reads the first entry of what Source.Send wrote. The sender can be another
// user, so nothing in r counts as true.
func OpenStream(r io.Reader) (*Stream, error) {
	s := &Stream{tr: tar.NewReader(bufio.NewReaderSize(endless{r}, partSize))}
	hdr, err := s.tr.Next()
	if err != nil {
		return nil, err
	}
	if hdr.Name != headName || hdr.Size > int64(headLimit) {
		return nil, errors.Wrap(ErrIncomplete, "the first entry is wrong")
	}
	head, err := io.ReadAll(s.tr)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(head, &s.head); err != nil {
		return nil, errors.Wrap(err, "failed to read the first entry")
	}
	return s, nil
}

// Extent returns how much data the sender announced.
func (s *Stream) Extent() Extent { return s.head.Extent }

// Note returns the note of the sender, or nil.
func (s *Stream) Note() jsontext.Value { return s.head.Note }

// endless is a reader that must not end. A tar.Reader takes the end of its input
// between two entries for the end of the archive.
type endless struct{ io.Reader }

func (e endless) Read(p []byte) (int, error) {
	n, err := e.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// ExtractConfig is the configuration of Stream.Extract.
type ExtractConfig struct {
	// To is the directory that gets the data. It must exist, and hold no file of the
	// data.
	//
	// [REQUIRED]
	To string
	// DiskReserve is the free space that the data leaves on its disk.
	//
	// [OPTIONAL] - Defaults to the free space at which a Core stops saving.
	DiskReserve *telem.Size
	// OnProgress is called with the bytes that Extract wrote and all that it writes.
	// Its calls do not overlap, and the first count never falls.
	//
	// [OPTIONAL]
	OnProgress func(written, total telem.Size)
}

var _ config.Config[ExtractConfig] = ExtractConfig{}

// Override implements config.Config.
func (c ExtractConfig) Override(other ExtractConfig) ExtractConfig {
	c.To = override.String(c.To, other.To)
	c.DiskReserve = override.Nil(c.DiskReserve, other.DiskReserve)
	c.OnProgress = override.Nil(c.OnProgress, other.OnProgress)
	return c
}

// Validate implements config.Config.
func (c ExtractConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("to", c.To)
	v.NotNil("on_progress", c.OnProgress)
	return v.Error()
}

// Extract writes the data to a directory, as files of this process, and syncs it. It
// returns validate.ErrValidation before the disk loses the free space to keep, and an
// error that matches ErrIncomplete when the content is not what the sender announced.
// What an Extract that fails wrote stays in the directory. Extract works once.
func (s *Stream) Extract(ctx context.Context, cfgs ...ExtractConfig) error {
	cfg, err := config.New(
		ExtractConfig{OnProgress: func(_, _ telem.Size) {}},
		cfgs...,
	)
	if err != nil {
		return err
	}
	if err = CheckRoom(cfg.To, s.head.Size, cfg.DiskReserve); err != nil {
		return err
	}
	cfg.OnProgress(0, s.head.Size)
	e := &extraction{
		ExtractConfig: cfg,
		fs:            xfs.NewDefault(xfs.UserRWX, xfs.UserRW),
		tr:            s.tr,
		head:          s.head.Extent,
		part:          make([]byte, partSize),
	}
	e.syncs.SetLimit(copyWorkers)
	err = readEntries(
		s.tr,
		func(string) bool { return true },
		func(dir string) error {
			e.dirs = append(e.dirs, dir)
			return os.Mkdir(e.path(dir), xfs.UserRWX)
		},
		func(file string, size int64) error { return e.write(ctx, file, size) },
	)
	if err = errors.Combine(err, e.syncs.Wait()); err != nil {
		return err
	}
	if e.got != e.head {
		return errors.Wrapf(
			ErrIncomplete,
			"%d of %d files came, with %s of %s",
			e.got.Files, e.head.Files, e.got.Size, e.head.Size,
		)
	}
	for _, dir := range append(e.dirs, ".") {
		if err = e.fs.SyncDir(e.path(dir)); err != nil {
			return err
		}
	}
	return nil
}

// extraction is an Extract that goes on.
type extraction struct {
	ExtractConfig
	fs   xfs.FS
	tr   *tar.Reader
	dirs []string
	part []byte
	// syncs sync the files. Syncs that wait at the same time share one flush of the
	// drive on macOS.
	syncs     errgroup.Group
	head, got Extent
}

func (e *extraction) path(name string) string {
	return filepath.Join(e.To, filepath.FromSlash(name))
}

// write writes the content of the current entry to the new file name.
func (e *extraction) write(ctx context.Context, name string, size int64) error {
	e.got.Files++
	if e.got.Files > e.head.Files || telem.Size(size) > e.head.Size-e.got.Size {
		return errors.Wrap(ErrIncomplete, "more came than the first entry says")
	}
	// O_EXCL also refuses a name that came before.
	f, err := e.fs.Open(e.path(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	if err = e.fill(ctx, f, telem.Size(size)); err != nil {
		return errors.Combine(errors.Wrapf(err, "failed to write %s", name), f.Close())
	}
	e.syncs.Go(func() error { return errors.Combine(f.Sync(), f.Close()) })
	return nil
}

// fill writes the next size bytes of the stream to f.
func (e *extraction) fill(ctx context.Context, f io.Writer, size telem.Size) error {
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := e.part[:min(size, partSize)]
		if _, err := io.ReadFull(e.tr, part); err != nil {
			return err
		}
		// The Core and other programs fill the disk during a copy that takes hours.
		if err := CheckRoom(e.To, telem.Size(len(part)), e.DiskReserve); err != nil {
			return err
		}
		if _, err := f.Write(part); err != nil {
			return err
		}
		size -= telem.Size(len(part))
		e.got.Size += telem.Size(len(part))
		e.OnProgress(e.got.Size, e.head.Size)
	}
	return nil
}
