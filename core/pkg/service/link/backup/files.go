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
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"time"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// dirname is the folder of the storage directory that holds the backups of each
	// linked Core, in a folder named after the key of its cluster.
	dirname    = "linked-backups"
	archiveExt = ".tar"
	// partialName is the file in the folder of a Core that a download writes.
	partialName = "download.partial"
	// roomInterval is how much of a backup is written between two checks of the disk.
	roomInterval = 64 * telem.Megabyte
)

// archiveFile matches the file of a whole backup: the Unix seconds of its time, padded
// so that names sort by time, then the version of the data and the name of the link. A
// version holds no underscore. The name is empty for a link named with only dots and
// spaces, which a file name cannot end in.
var archiveFile = regexp.MustCompile(`^(\d{10,})_([^_]+)_(.*)\.tar$`)

// errHere marks an error of the disk of this Core, not of the download.
var errHere = errors.New("this Core cannot store the backup")

// List returns the backups that this Core keeps, Core by Core and the oldest first.
func (s *Service) List() ([]Backup, error) {
	folders, err := s.files.List("")
	if err != nil {
		return nil, err
	}
	backups := []Backup{}
	for _, folder := range folders {
		key, err := uuid.Parse(folder.Name())
		if err != nil || !folder.IsDir() {
			continue
		}
		ofCore, err := s.listOf(key)
		if err != nil {
			return nil, err
		}
		backups = append(backups, ofCore...)
	}
	return backups, nil
}

// Open opens the tar archive of the backup with the given key. The caller must close
// it. It returns an error that wraps query.ErrNotFound when this Core keeps no such
// backup.
func (s *Service) Open(key Key) (io.ReadCloser, error) {
	file, err := s.find(key)
	if err != nil {
		return nil, err
	}
	return s.files.Open(file, os.O_RDONLY)
}

// Delete deletes the backups with the given keys. It ignores a key that matches none.
func (s *Service) Delete(keys ...Key) error {
	for _, key := range keys {
		file, err := s.find(key)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err = xfs.Remove(s.files, file); err != nil {
			return err
		}
		if err = s.files.SyncDir(path.Dir(file)); err != nil {
			return err
		}
	}
	return nil
}

// listOf returns the backups of the Core with the given cluster key, the oldest first.
func (s *Service) listOf(core uuid.UUID) ([]Backup, error) {
	if exists, err := s.files.Exists(core.String()); err != nil || !exists {
		return nil, err
	}
	infos, err := s.files.List(core.String())
	if err != nil {
		return nil, err
	}
	var backups []Backup
	for _, info := range infos {
		match := archiveFile.FindStringSubmatch(info.Name())
		if info.IsDir() || match == nil {
			continue
		}
		seconds, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, err
		}
		backups = append(backups, Backup{
			Core:    core,
			Time:    telem.NewTimeStamp(time.Unix(seconds, 0)),
			Version: match[2],
			Name:    match[3],
			Size:    telem.Size(info.Size()),
		})
	}
	return backups, nil
}

// newest returns the newest backup of the Core with the given cluster key, or nil for
// none.
func (s *Service) newest(core uuid.UUID) (*Backup, error) {
	backups, err := s.listOf(core)
	if err != nil || len(backups) == 0 {
		return nil, err
	}
	return &backups[len(backups)-1], nil
}

func (s *Service) find(key Key) (string, error) {
	backups, err := s.listOf(key.Core)
	if err != nil {
		return "", err
	}
	for _, b := range backups {
		if b.Time == key.Time {
			return b.file()
		}
	}
	return "", errors.Wrapf(
		query.ErrNotFound, "this Core keeps no backup of the Core %s from %s",
		key.Core, key.Time,
	)
}

// file returns the path of the archive of b.
func (b Backup) file() (string, error) {
	name, err := filename.Sanitize(
		fmt.Sprintf("%010d_%s_%s", b.Time.Time().Unix(), b.Version, b.Name),
		archiveExt,
	)
	return path.Join(b.Core.String(), name), err
}

// removePartials removes what downloads that did not end left.
func (s *Service) removePartials() error {
	folders, err := s.files.List("")
	if err != nil {
		return err
	}
	for _, folder := range folders {
		partial := path.Join(folder.Name(), partialName)
		if exists, err := s.files.Exists(partial); err != nil {
			return err
		} else if !exists {
			continue
		}
		if err = xfs.Remove(s.files, partial); err != nil {
			return err
		}
	}
	return nil
}

// checkRoom returns an error, marked with errHere, when the disk has no room for one
// more backup of the size of newest, which is nil for none.
func (s *Service) checkRoom(newest *Backup) error {
	var size telem.Size
	if newest != nil {
		size = newest.Size
	}
	return markHere(s.cfg.Storage.CheckRoom(size))
}

// store keeps the archive that r reads as the backup with key, of the Core that l leads
// to. It returns storage.ErrInvalidBackup for an archive that is not whole, an error
// marked with errHere when this Core cannot write it, and any error of r. It keeps no
// part of an archive that is not whole.
func (s *Service) store(
	l link.Link,
	key Key,
	r io.Reader,
) (b Backup, err error) {
	dir := key.Core.String()
	if _, err = s.files.Sub(dir); err != nil {
		return Backup{}, markHere(err)
	}
	partial := path.Join(dir, partialName)
	defer func() {
		if err != nil {
			err = errors.Combine(err, xfs.Remove(s.files, partial))
		}
	}()
	version, size, err := s.writePartial(partial, r)
	if err != nil {
		return Backup{}, err
	}
	b = Backup{Key: key, Version: version, Name: l.Name, Size: size}
	file, err := b.file()
	if err != nil {
		return Backup{}, markHere(err)
	}
	if err = s.finish(partial, file, key); err != nil {
		return Backup{}, markHere(err)
	}
	if err = errors.Join(s.files.SyncDir(dir), s.files.SyncDir("")); err != nil {
		return Backup{}, markHere(err)
	}
	return b, nil
}

// finish gives the whole archive in partial the name file, as the last backup made.
func (s *Service) finish(partial, file string, key Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := xfs.Replace(s.files, partial, file); err != nil {
		return err
	}
	s.made[key.Core] = key.Time
	return nil
}

// lastMade returns when this Service made the last backup of the Core with the given
// cluster key, or zero for none.
func (s *Service) lastMade(core uuid.UUID) telem.TimeStamp {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.made[core]
}

// writePartial writes the archive that r reads to the file name and makes it durable.
// It returns the version and the size of the archive.
func (s *Service) writePartial(
	name string,
	r io.Reader,
) (version string, size telem.Size, err error) {
	f, err := s.files.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return "", 0, markHere(err)
	}
	defer func() { err = errors.Combine(err, markHere(f.Close())) }()
	w := &archiveWriter{File: f, checkRoom: s.cfg.Storage.CheckRoom}
	written := io.TeeReader(r, w)
	if version, err = storage.CheckBackup(written); err != nil {
		return "", 0, err
	}
	// A download that ends well has nothing after the archive.
	if _, err = io.Copy(io.Discard, written); err != nil {
		return "", 0, err
	}
	return version, w.size, markHere(f.Sync())
}

// prune removes the oldest backups of the Core with the given cluster key over keep,
// but never the last one that this Service made. A clock that was set back can make
// that one
// older than the others.
func (s *Service) prune(core uuid.UUID, keep uint32) error {
	s.mu.Lock()
	backups, err := s.listOf(core)
	latest := s.made[core]
	s.mu.Unlock()
	if err != nil || len(backups) == 0 {
		return err
	}
	if latest == 0 {
		latest = backups[len(backups)-1].Time
	}
	over := len(backups) - int(keep)
	for _, old := range backups {
		if over <= 0 {
			break
		}
		if old.Time == latest {
			continue
		}
		if err = s.Delete(old.Key); err != nil {
			return err
		}
		over--
		s.cfg.L.Info(
			"removed an old backup of a linked Core",
			zap.String("link", old.Name),
			zap.Stringer("time", old.Time),
		)
	}
	return nil
}

// archiveWriter is a file that ends a write before it takes the room that checkRoom
// keeps. Its errors are marked with errHere.
type archiveWriter struct {
	xfs.File
	checkRoom func(telem.Size) error
	size      telem.Size
	// checked is the size at which the writer checks the disk again.
	checked telem.Size
}

// Write implements io.Writer.
func (w *archiveWriter) Write(p []byte) (int, error) {
	if w.size >= w.checked {
		if err := w.checkRoom(roomInterval); err != nil {
			if w.size > 0 {
				err = errors.Wrapf(
					err, "after %d MB of the backup", w.size/telem.Megabyte,
				)
			}
			return 0, markHere(err)
		}
		w.checked = w.size + roomInterval
	}
	n, err := w.File.Write(p)
	w.size += telem.Size(n)
	return n, markHere(err)
}

// markHere marks err with errHere. It returns nil for a nil err.
func markHere(err error) error { return errors.Mark(err, errHere) }
