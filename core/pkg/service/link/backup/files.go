// Copyright 2026 Synnax Labs, Inc.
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
	"strings"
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
	// link, in a folder named after its key.
	dirname       = "linked-backups"
	archiveExt    = ".tar"
	partialSuffix = ".partial"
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

// List returns the backups that this Core keeps, link by link and the oldest first.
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
		ofLink, err := s.listOf(key)
		if err != nil {
			return nil, err
		}
		backups = append(backups, ofLink...)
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

// listOf returns the backups of the link with the given key, the oldest first.
func (s *Service) listOf(key link.Key) ([]Backup, error) {
	if exists, err := s.files.Exists(key.String()); err != nil || !exists {
		return nil, err
	}
	infos, err := s.files.List(key.String())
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
			Link:    key,
			Time:    telem.NewTimeStamp(time.Unix(seconds, 0)),
			Version: match[2],
			Name:    match[3],
			Size:    telem.Size(info.Size()),
		})
	}
	return backups, nil
}

// newest returns the newest backup of the link with the given key, or nil for none.
func (s *Service) newest(key link.Key) (*Backup, error) {
	backups, err := s.listOf(key)
	if err != nil || len(backups) == 0 {
		return nil, err
	}
	return &backups[len(backups)-1], nil
}

func (s *Service) find(key Key) (string, error) {
	backups, err := s.listOf(key.Link)
	if err != nil {
		return "", err
	}
	for _, b := range backups {
		if b.Time == key.Time {
			return b.file()
		}
	}
	return "", errors.Wrapf(
		query.ErrNotFound, "this Core keeps no backup of the link %s from %s",
		key.Link, key.Time,
	)
}

// file returns the path of the archive of b.
func (b Backup) file() (string, error) {
	name, err := filename.Sanitize(
		fmt.Sprintf("%010d_%s_%s", b.Time.Time().Unix(), b.Version, b.Name),
		archiveExt,
	)
	return path.Join(b.Link.String(), name), err
}

// removePartial removes what a download that did not end left in the folder of a link.
func (s *Service) removePartial(key link.Key) error {
	if exists, err := s.files.Exists(key.String()); err != nil || !exists {
		return err
	}
	infos, err := s.files.List(key.String())
	if err != nil {
		return err
	}
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), partialSuffix) {
			if err = xfs.Remove(
				s.files, path.Join(key.String(), info.Name()),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRoom returns an error, marked with errHere, when the disk has no room for one
// more backup of the size of the newest one of the link.
func (s *Service) checkRoom(key link.Key) error {
	newest, err := s.newest(key)
	if err == nil {
		var size telem.Size
		if newest != nil {
			size = newest.Size
		}
		err = s.cfg.Storage.CheckRoom(size)
	}
	return markHere(err)
}

// store keeps the archive that r reads as a backup of l from the time at. It returns
// storage.ErrInvalidBackup for an archive that is not whole, an error marked with
// errHere when this Core cannot write it, and any error of r. It keeps no part of an
// archive that is not whole.
func (s *Service) store(
	l link.Link,
	at telem.TimeStamp,
	r io.Reader,
) (b Backup, err error) {
	dir := l.Key.String()
	if _, err = s.files.Sub(dir); err != nil {
		return Backup{}, markHere(err)
	}
	partial := path.Join(dir, strconv.FormatInt(at.Time().Unix(), 10)+partialSuffix)
	defer func() {
		if err != nil {
			err = errors.Combine(err, xfs.Remove(s.files, partial))
		}
	}()
	version, size, err := s.writePartial(partial, r)
	if err != nil {
		return Backup{}, err
	}
	b = Backup{Link: l.Key, Time: at, Version: version, Name: l.Name, Size: size}
	file, err := b.file()
	if err != nil {
		return Backup{}, markHere(err)
	}
	if err = xfs.Replace(s.files, partial, file); err != nil {
		return Backup{}, markHere(err)
	}
	if err = errors.Join(s.files.SyncDir(dir), s.files.SyncDir("")); err != nil {
		return Backup{}, markHere(err)
	}
	return b, nil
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

// prune removes the oldest backups of the link of b over keep, but never b. A clock
// that was set back can make b older than the others.
func (s *Service) prune(b Backup, keep uint32) error {
	backups, err := s.listOf(b.Link)
	if err != nil {
		return err
	}
	over := len(backups) - int(keep)
	for _, old := range backups {
		if over <= 0 {
			break
		}
		if old.Time == b.Time {
			continue
		}
		if err = s.Delete(old.Key); err != nil {
			return err
		}
		over--
		s.cfg.L.Info(
			"removed an old backup of a linked Core",
			zap.String("link", b.Name),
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
