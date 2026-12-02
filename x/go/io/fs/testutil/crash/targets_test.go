// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package crash_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
	"math"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/set"
)

// script is the plan of an engine for one commit. The steps run on the disk of the
// workload, in order: begin at the open, commit, and end at the close. An engine on a
// crash image holds the commit when the file log holds one whole frame.
type script struct {
	begin  func(fs xfs.FS) error
	commit func(fs xfs.FS, frame []byte) error
	end    func() error
	// side names a file. An engine on a crash image loses the commit when the byte at
	// sideAt of that file is zero.
	side   string
	sideAt int
	// zeroed and mixed count the crash images whose log held only zeros, and whose log
	// held bytes that the steps never wrote. lost counts the images in which the side
	// file took the commit.
	zeroed, mixed, lost int
	began               bool
}

type scripted struct {
	fs xfs.FS
	*script
	record *crash.Record
	image  bool
}

// filler is the byte of each file that a script writes before the commit.
const filler = 'a'

// frame returns the bytes that hold the payload in the log: the length, the payload,
// and one end byte.
func frame(payload []byte) []byte {
	out := binary.LittleEndian.AppendUint32(nil, xmath.MustNarrow[uint32](len(payload)))
	return append(append(out, payload...), 0xFF)
}

func (s *script) open(_ context.Context, fs xfs.FS) (crash.Engine, error) {
	e := &scripted{fs: fs, script: s, image: s.began}
	if !s.began {
		s.began = true
		if err := s.begin(fs); err != nil {
			return nil, err
		}
		return e, nil
	}
	exists, err := fs.Exists("log")
	if err != nil {
		return nil, err
	}
	if !exists {
		return e, nil
	}
	data, err := xfs.ReadFile(fs, "log")
	if err != nil {
		return nil, err
	}
	size := len(data) - 5
	switch {
	case len(data) == 0 || bytes.Equal(data, bytes.Repeat([]byte{filler}, len(data))):
	case bytes.Equal(data, make([]byte, len(data))):
		s.zeroed++
	case size >= 0 && int(binary.LittleEndian.Uint32(data)) == size:
		e.record = &crash.Record{ID: 1, Payload: data[4 : 4+size]}
	case size < 0 || int(binary.LittleEndian.Uint32(data)) != size+1:
		s.mixed++
	}
	if s.side == "" || e.record == nil {
		return e, nil
	}
	if side, err := xfs.ReadFile(fs, s.side); err != nil {
		return nil, err
	} else if len(side) > s.sideAt && side[s.sideAt] == 0 {
		e.record = nil
		s.lost++
	}
	return e, nil
}

func (e *scripted) Commit(
	_ context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	e.record = &r
	return crash.Durable, e.commit(e.fs, frame(r.Payload))
}

func (e *scripted) Recovered(context.Context) ([]crash.Record, error) {
	if e.record == nil {
		return nil, nil
	}
	return []crash.Record{*e.record}, nil
}

func (e *scripted) Close() error {
	if e.image || e.end == nil {
		return nil
	}
	return e.end()
}

// wide is an engine that keeps one commit in three blocks of one file.
type wide struct {
	f       xfs.File
	records []crash.Record
}

func (w *wide) Commit(
	_ context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	data := bytes.Repeat([]byte{filler}, 3*blockSize)
	binary.LittleEndian.PutUint32(data, xmath.MustNarrow[uint32](len(r.Payload)))
	copy(data[4:], r.Payload)
	w.records = []crash.Record{r}
	return crash.Durable, put(w.f, data)
}

func (w *wide) Recovered(
	context.Context,
) ([]crash.Record, error) {
	return w.records, nil
}

func (w *wide) Close() error { return w.f.Close() }

// put writes data to the end of f and syncs f.
func put(f xfs.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

var _ = Describe("Targets of lasting corruption", func() {
	run := func(ctx context.Context, s *script) error {
		return violation(ctx, crash.Config{
			Open:    s.open,
			Commits: 1,
			Stride:  1,
			Profile: crash.NewCorruption,
		})
	}

	It("Should hold an ack from before the first sync that changed a block",
		func(ctx SpecContext) {
			var log, side xfs.File
			s := &script{side: "side"}
			// Five events. The side file is a durable block of zeros, which changes no
			// byte.
			s.begin = func(fs xfs.FS) (err error) {
				if log, err = fs.Open("log", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				if side, err = fs.Open("side", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				return errors.Join(fs.SyncDir(""), put(side, make([]byte, blockSize)))
			}
			// Three events. The ack follows event 8, the sync of the log.
			s.commit = func(_ xfs.FS, frame []byte) error {
				if _, err := side.WriteAt([]byte{1}, 0); err != nil {
					return err
				}
				return put(log, frame)
			}
			// Event 9 is the first sync that changes the block of the side file.
			s.end = func() error {
				return errors.Join(side.Sync(), side.Close(), log.Close())
			}
			err := run(ctx, s)
			var v *crash.Violation
			Expect(errors.As(err, &v)).To(BeTrue())
			Expect(v.Rule).To(Equal(crash.R1))
			Expect(v.Event).To(Equal(9))
		},
	)

	It("Should let the engine lose a commit from the first sync that changed a block",
		func(ctx SpecContext) {
			var log, side xfs.File
			s := &script{side: "side"}
			// Event 5 is the first sync that changes the block of the side file.
			s.begin = func(fs xfs.FS) (err error) {
				if log, err = fs.Open("log", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				if side, err = fs.Open("side", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				return errors.Join(fs.SyncDir(""), put(side, []byte{1}))
			}
			// The ack follows event 8, the sync of the log.
			s.commit = func(_ xfs.FS, frame []byte) error {
				if _, err := side.Write([]byte{1}); err != nil {
					return err
				}
				return put(log, frame)
			}
			// Event 9 changes the block of the side file again.
			s.end = func() error {
				return errors.Join(side.Sync(), side.Close(), log.Close())
			}
			Expect(run(ctx, s)).To(Succeed())
			Expect(s.lost).To(BeNumerically(">", 0))
		},
	)

	It("Should hold an ack from before the first sync into a later block",
		func(ctx SpecContext) {
			var log, side xfs.File
			ones := bytes.Repeat([]byte{1}, 5000)
			s := &script{side: "side", sideAt: blockSize}
			// Five events. The side file holds 100 durable bytes.
			s.begin = func(fs xfs.FS) (err error) {
				if log, err = fs.Open("log", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				if side, err = fs.Open("side", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				return errors.Join(fs.SyncDir(""), put(side, ones[:100]))
			}
			// Three events. The ack follows event 8, the sync of the log.
			s.commit = func(_ xfs.FS, frame []byte) error {
				if _, err := side.Write(ones); err != nil {
					return err
				}
				return put(log, frame)
			}
			// Event 9 is the first sync into the second block of the side file. Event
			// 11 adds a byte to that block.
			s.end = func() error {
				return errors.Join(
					side.Sync(),
					put(side, ones[:1]),
					side.Close(),
					log.Close(),
				)
			}
			err := run(ctx, s)
			var v *crash.Violation
			Expect(errors.As(err, &v)).To(BeTrue())
			Expect(v.Rule).To(Equal(crash.R1))
			Expect(v.Event).To(Equal(11))
		},
	)

	It("Should make any one block of the unit stale", func(ctx SpecContext) {
		stale := set.Set[int]{}
		// The engine keeps its one commit in three blocks, which one sync makes
		// durable. On a crash image it holds the commit when no block is zeros.
		open := func(_ context.Context, fs xfs.FS) (crash.Engine, error) {
			f, err := fs.Open("log", os.O_CREATE|os.O_RDWR)
			if err != nil {
				return nil, err
			}
			e := &wide{f: f}
			if _, image := fs.(*fault.FS); !image {
				if err = fs.SyncDir(""); err != nil {
					return nil, errors.Combine(err, f.Close())
				}
				return e, nil
			}
			data, err := xfs.ReadFile(fs, "log")
			if err != nil {
				return nil, errors.Combine(err, f.Close())
			}
			if len(data) == 0 {
				return e, nil
			}
			zero := make([]byte, blockSize)
			for block := range 3 {
				if bytes.Equal(data[block*blockSize:(block+1)*blockSize], zero) {
					stale.Add(block)
					return e, nil
				}
			}
			size := binary.LittleEndian.Uint32(data)
			e.records = []crash.Record{{ID: 1, Payload: data[4 : 4+size]}}
			return e, nil
		}
		for runKey := range uint64(32) {
			Expect(violation(ctx, crash.Config{
				RunKey:  runKey,
				Open:    open,
				Commits: 1,
				Stride:  1,
				Profile: crash.NewCorruption,
			})).To(Succeed())
		}
		Expect(stale.Slice()).To(ConsistOf(0, 1, 2))
	})

	It("Should not change an older file that an image holds at the path of the newest",
		func(ctx SpecContext) {
			var log xfs.File
			s := &script{}
			s.begin = func(fs xfs.FS) error {
				old, err := fs.Open("log", os.O_CREATE|os.O_RDWR)
				if err != nil {
					return err
				}
				err = errors.Join(
					put(old, bytes.Repeat([]byte{filler}, 8192)),
					old.Close(),
					fs.SyncDir(""),
					fs.Remove("log"),
				)
				if err != nil {
					return err
				}
				log, err = fs.Open("log", os.O_CREATE|os.O_RDWR)
				return err
			}
			// Between the two syncs, a crash image holds the old file at the path. The
			// old file is a target until the sync of the new file, so the counts start
			// there.
			s.commit = func(fs xfs.FS, frame []byte) error {
				if err := put(log, frame); err != nil {
					return err
				}
				s.zeroed, s.mixed = 0, 0
				return fs.SyncDir("")
			}
			s.end = func() error { return log.Close() }
			Expect(run(ctx, s)).To(Succeed())
			Expect(s.mixed).To(BeZero())
			Expect(s.zeroed).To(BeNumerically(">", 0))
		},
	)

	It("Should not change a file that a Sync made shorter than the unit",
		func(ctx SpecContext) {
			var log, side xfs.File
			s := &script{}
			s.begin = func(fs xfs.FS) (err error) {
				if log, err = fs.Open("log", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				if side, err = fs.Open("side", os.O_CREATE|os.O_RDWR); err != nil {
					return err
				}
				return errors.Join(
					fs.SyncDir(""),
					put(side, bytes.Repeat([]byte{1}, 8192)),
				)
			}
			s.commit = func(_ xfs.FS, frame []byte) error { return put(log, frame) }
			// The unit is the bytes at 8192 of the side file. Then a cut to 100 bytes
			// changes no byte, so the unit stays past the end of the file.
			s.end = func() error {
				_, err := side.WriteAt([]byte{2}, 8192)
				return errors.Join(
					err,
					side.Sync(),
					side.Truncate(100),
					side.Sync(),
					side.Close(),
					log.Close(),
				)
			}
			Expect(run(ctx, s)).To(Succeed())
		},
	)

	It("Should follow a file through a rename", func(ctx SpecContext) {
		var log xfs.File
		s := &script{}
		s.begin = func(fs xfs.FS) (err error) {
			if log, err = fs.Open("tmp", os.O_CREATE|os.O_RDWR); err != nil {
				return err
			}
			return fs.SyncDir("")
		}
		// The end byte goes to the file after the rename, in the block of the frame.
		s.commit = func(fs xfs.FS, frame []byte) error {
			return errors.Join(
				put(log, frame[:len(frame)-1]),
				fs.Rename("tmp", "log"),
				fs.SyncDir(""),
				put(log, frame[len(frame)-1:]),
			)
		}
		s.end = func() error { return log.Close() }
		Expect(run(ctx, s)).To(Succeed())
		Expect(s.zeroed).To(BeNumerically(">", 0))
	})
})

// headedLog is a log in one file: a header block, which each commit writes again with
// the count of records, and the records from 4096 on. So each Sync changes two ranges:
// the header and the newest record. Recovery keeps the records before a bad one, or
// with dropped, keeps none.
type headedLog struct {
	f       xfs.File
	records []crash.Record
	off     int64
	dropped bool
}

const headedStart = 4096

func openHeadedLog(dropped bool) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(_ context.Context, fs xfs.FS) (crash.Engine, error) {
		exists, err := fs.Exists("log")
		if err != nil {
			return nil, err
		}
		f, err := fs.Open("log", os.O_CREATE|os.O_RDWR)
		if err != nil {
			return nil, err
		}
		l := &headedLog{f: f, off: headedStart, dropped: dropped}
		if exists {
			err = l.scan()
		} else {
			err = fs.SyncDir("")
		}
		if err != nil {
			return nil, errors.Combine(err, f.Close())
		}
		return l, nil
	}
}

func (l *headedLog) scan() error {
	data, err := io.ReadAll(io.NewSectionReader(l.f, 0, math.MaxInt64))
	if err != nil {
		return err
	}
	for int(l.off)+plainHeader <= len(data) {
		rec := data[l.off:]
		n := plainHeader + int(binary.LittleEndian.Uint32(rec[4:]))
		if n > len(rec) || binary.LittleEndian.Uint32(rec) != crc32.Checksum(
			rec[4:n],
			castagnoli,
		) {
			if l.dropped {
				l.records = nil
			}
			return nil
		}
		id := binary.LittleEndian.Uint64(rec[8:])
		l.records = append(l.records, crash.Record{ID: id, Payload: rec[plainHeader:n]})
		l.off += int64(n)
	}
	return nil
}

func (l *headedLog) Commit(
	_ context.Context,
	r crash.Record,
	want crash.Ack,
) (crash.Ack, error) {
	rec := make([]byte, plainHeader+len(r.Payload))
	binary.LittleEndian.PutUint32(rec[4:], xmath.MustNarrow[uint32](len(r.Payload)))
	binary.LittleEndian.PutUint64(rec[8:], r.ID)
	copy(rec[plainHeader:], r.Payload)
	binary.LittleEndian.PutUint32(rec, crc32.Checksum(rec[4:], castagnoli))
	count := binary.LittleEndian.AppendUint64(nil, uint64(len(l.records)+1))
	if _, err := l.f.WriteAt(rec, l.off); err != nil {
		return 0, err
	}
	if _, err := l.f.WriteAt(count, 0); err != nil {
		return 0, err
	}
	if err := l.f.Sync(); err != nil {
		return 0, err
	}
	l.off += int64(len(rec))
	l.records = append(l.records, r)
	return want, nil
}

func (l *headedLog) Recovered(context.Context) ([]crash.Record, error) {
	return l.records, nil
}

func (l *headedLog) Close() error { return l.f.Close() }

var _ = DescribeTable("Should bound a loss by the written range of the stale block",
	func(ctx SpecContext, dropped bool, caught types.GomegaMatcher) {
		var found []string
		for runKey := range uint64(32) {
			err := violation(ctx, crash.Config{
				RunKey:  runKey,
				Open:    openHeadedLog(dropped),
				Commits: 40,
				Stride:  1,
				Profile: crash.NewCorruption,
			})
			if err != nil {
				Expect(broke(err)).To(Equal(crash.R1))
				found = append(found, err.Error())
			}
		}
		Expect(found).To(caught)
	},
	Entry("and pass a log that keeps the records before a stale block",
		false, BeEmpty()),
	Entry("and catch a log that drops every record at a stale block",
		true, Not(BeEmpty())),
)
