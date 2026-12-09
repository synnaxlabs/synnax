// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"path"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// logSpaceFS fails each write of a log file other than log 1 while full is true.
type logSpaceFS struct {
	xfs.FS
	full *atomic.Bool
}

func (f logSpaceFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return logSpaceFS{FS: sub, full: f.full}, nil
}

func (f logSpaceFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") ||
		path.Base(name) == log.Name(1) {
		return file, err
	}
	return logSpaceFile{File: file, full: f.full}, nil
}

type logSpaceFile struct {
	xfs.File
	full *atomic.Bool
}

func (f logSpaceFile) WriteAt(p []byte, off int64) (int, error) {
	if f.full.Load() {
		return 0, syscall.ENOSPC
	}
	return f.File.WriteAt(p, off)
}

var _ = Describe("A full log", func() {
	It("Should take writes again with no restart once the disk has space for the "+
		"next log", func(ctx SpecContext) {
		var full atomic.Bool
		full.Store(true)
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			logSpaceFS{FS: mem, full: &full},
			cesium.WithPointerLog(),
		)
		key := GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		open := func(i int) (*cesium.Writer, error) {
			return db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			})
		}
		// write writes, commits, and syncs the sample of key at i seconds.
		write := func(w *cesium.Writer, i int) error {
			fr := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(telem.TimeStamp(i)))
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync()
		}
		w := MustSucceed(open(1))
		i := 1
		var err error
		for ; err == nil; i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			err = write(w, i)
		}
		Expect(err).To(MatchError(ContainSubstring("log file is full")))
		Expect(w.Close()).To(MatchError(ContainSubstring("log file is full")))
		full.Store(false)
		Eventually(func() error {
			i++
			w, err := open(i)
			if err != nil {
				return err
			}
			return errors.Join(write(w, i), w.Close())
		}).WithTimeout(10 * time.Second).Should(Succeed())
	})
})
