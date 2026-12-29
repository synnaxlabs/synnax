// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// wiring is the log, the state, and the checkpointer of one root on one executor, wired
// as the engine wires them. An owner that a spec leaves out is nil.
type wiring struct {
	l  *log.Log
	st *state.State
	cp *checkpoint.Owner
	// ready gets each log that the checkpointer prepared, and switched each log that
	// the log owner switched to.
	ready, switched chan uint64
	errs            *ownerErrs
}

// owns says which owners a wiring has.
type owns struct{ log, state, heads bool }

// wire wires the owners of has on fs and exec, and runs none of them.
func wire(fs xfs.FS, exec func(func()), has owns) *wiring {
	GinkgoHelper()
	w := &wiring{
		ready:    make(chan uint64, 64),
		switched: make(chan uint64, 64),
		errs:     &ownerErrs{},
	}
	if has.state {
		w.openState(exec)
	}
	if has.heads {
		w.openHeads(fs, exec)
	}
	if has.log {
		w.startLog(fs, exec)
	}
	return w
}

func (w *wiring) openState(exec func(func())) {
	GinkgoHelper()
	w.st = MustSucceed(state.Open(state.Config{
		Versions: set.New[uint16](1),
		Version:  testutil.Version(1),
		Append: func(e *log.Entry) {
			if w.l != nil {
				w.l.Append(e)
			}
		},
		Executor: exec,
		OnHead: func(g uint64, s *state.Snapshot) {
			if w.cp != nil {
				w.cp.Head(g, s)
			}
		},
		Bounds: state.Bounds{
			Length:   1 << 30,
			Pointers: 4096,
			Span:     7 * telem.Day,
		},
		Now: func() telem.TimeStamp { return 0 },
	}, &state.Snapshot{Limits: state.Limits{Segments: 1, Alignments: 1}}))
}

func (w *wiring) openHeads(fs xfs.FS, exec func(func())) {
	GinkgoHelper()
	w.cp = MustSucceed(checkpoint.New(checkpoint.Config{
		FS:      fs,
		DB:      db,
		LogSize: logSize,
		OnPrepared: func(next uint64, err error) {
			w.l.Prepared(next, err)
			if err == nil {
				w.ready <- next
			}
		},
		OnFailed: func(_ uint64, err error) { w.errs.add(err) },
		Executor: exec,
	}))
}

// startLog starts log 1 over the owners that w has. With no checkpointer, the spec
// prepares log 2 before the start.
func (w *wiring) startLog(fs xfs.FS, exec func(func())) {
	GinkgoHelper()
	cfg := log.Config{
		FS:        fs,
		Executor:  exec,
		OnDurable: func(uint64, []log.Record) {},
		OnRefused: func([]log.Record, error) {},
		OnSwitched: func(g uint64) {
			w.cp.Head(g, &state.Snapshot{})
			w.switched <- g
		},
		Prepare: func(next uint64) {
			if next == 2 {
				w.l.Prepared(next, nil)
			}
		},
		DB:            db,
		Generation:    1,
		Sequence:      1,
		DeleteReserve: reserve,
	}
	if w.cp != nil {
		cfg.Prepare = w.cp.Prepare
	}
	if w.st != nil {
		cfg.OnDurable = func(sequence uint64, records []log.Record) {
			w.errs.add(w.st.Durable(sequence, records))
		}
		cfg.OnRefused = func(records []log.Record, err error) {
			w.errs.add(w.st.Refused(records, err))
		}
		cfg.OnSwitched = func(g uint64) {
			w.errs.add(w.st.Switch(g))
			w.switched <- g
		}
	}
	w.l = MustSucceed(log.Start(cfg))
}

// owners runs the log, the state, and the checkpointer of fs on exec, and returns the
// log and the state.
func owners(fs xfs.FS, exec func(func())) (*log.Log, *state.State) {
	GinkgoHelper()
	Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
	Expect(checkpoint.Write(fs, db, 1, &state.Snapshot{
		Limits: state.Limits{Segments: 1, Alignments: 1},
	})).To(Succeed())
	w := wire(fs, exec, owns{log: true, state: true, heads: true})
	// The owners stop, and the spec waits for them, before the leak check.
	runOwners(w.errs, w.st.Run, w.l.Run, runOf(w.cp))
	// The log switches only once the next log is prepared.
	Eventually(w.ready).WithTimeout(10 * time.Second).Should(Receive(Equal(uint64(2))))
	return w.l, w.st
}

// fill appends filler entries to l until they pass three quarters of a log of logSize.
func fill(l *log.Log) chan error {
	done := make(chan error, 1)
	go func() {
		for i := range uint32(logSize/4*3/(16*intents) + 2) {
			var e log.Entry
			for k := range uint32(intents) {
				e.Add(&log.Intent{Key: 1_000_000 + i*intents + k})
			}
			if _, err := l.Append(&e).Wait(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	return done
}

// sealSequence returns the sequence of the first entry of the log file b, of
// generation 2, that holds a Seal, or 0. It reads each frame at the end of the one
// before it, or at the next block boundary.
func sealSequence(b []byte) uint64 {
	GinkgoHelper()
	at := int64(log.FramesStart)
	for at+log.FrameHeaderSize <= int64(len(b)) {
		f, err := log.DecodeFrame(b[at:], db, 2, uint64(at))
		if err != nil {
			aligned := (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
			if aligned == at || aligned+log.FrameHeaderSize > int64(len(b)) {
				return 0
			}
			at = aligned
			if f, err = log.DecodeFrame(b[at:], db, 2, uint64(at)); err != nil {
				return 0
			}
		}
		seq := f.Sequence
		for off := 0; off < len(f.Entries); seq++ {
			var d log.Decoder
			n := MustSucceed(d.Reset(f.Entries[off:]))
			for {
				r, ok := MustSucceed2(d.Next())
				if !ok {
					break
				}
				if _, sealed := r.(*log.Seal); sealed {
					return seq
				}
			}
			off += n
		}
		at += int64(f.Size())
	}
	return 0
}

var _ = Describe("Switch check", func() {
	It("Should switch logs when the executor runs one job at a time", func() {
		l, _ := owners(xfs.NewMem(), executor(true))
		Eventually(fill(l)).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
	})

	It("Should write a head at a switch that covers no entry of the next log, when "+
		"the next log holds a Seals entry", func() {
		fs := xfs.NewMem()
		l, st := owners(fs, func(f func()) { go f() })
		// An open segment that no writer holds, whose first stamp is more than 7 days
		// from the clock, gets a Seal in the next log.
		at := int64(7*telem.Day) + 1
		w := MustSucceed(st.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 5, DataType: 4}},
			Clock: 5,
			Start: telem.TimeStamp(at),
		}))
		id := MustSucceed(w.NewSegment(5))
		number := MustSucceed(w.NewAlignment())
		c := &log.Commit{
			Samples: 1, Alignment: uint64(number) << 32, First: at, Last: at,
			Slots: []log.Slot{{Segment: id, Length: 8, TailCRC: 7}},
		}
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		var e log.Entry
		e.Add(&log.Create{Segment: id, Key: 5, Clock: 5, Version: 1, DataType: 4})
		e.Add(c)
		MustSucceed(l.Append(&e).Wait())
		Expect(w.Close()).To(Succeed())
		Eventually(fill(l)).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
		var head *state.Snapshot
		Eventually(func() error {
			var err error
			_, head, err = checkpoint.Read(fs, 2)
			return err
		}).WithTimeout(10 * time.Second).Should(Succeed())
		f := MustSucceed(fs.Open(log.Name(2), os.O_RDONLY))
		b := make([]byte, log.FramesStart+log.MaxFrame)
		n, err := f.ReadAt(b, 0)
		Expect(err).To(Or(Not(HaveOccurred()), MatchError(io.EOF)))
		Expect(f.Close()).To(Succeed())
		b = b[:n]
		lh := MustSucceed(log.DecodeHeader(b, db, 2, 0))
		sealed := sealSequence(b)
		Expect(sealed).ToNot(BeZero(), "log 2 holds no Seal of the open segment")
		Expect(head.Sequence).To(Equal(lh.Sequence - 1))
		Expect(sealed).To(BeNumerically(">", head.Sequence))
	})

	It("Should refuse a head whose chunk table offset wraps past 2^64, with no panic",
		func() {
			b := make([]byte, 4320)
			copy(b, "CSCHKPT\x00")
			binary.LittleEndian.PutUint16(b[8:], 1)
			b[10] = 4
			binary.LittleEndian.PutUint64(b[16:], 7)
			binary.LittleEndian.PutUint64(b[24:], 3)
			chunks := uint64(18445618242517995996)
			binary.LittleEndian.PutUint64(b[64:], 4320)
			binary.LittleEndian.PutUint64(b[72:], chunks-216)
			binary.LittleEndian.PutUint32(b[80:], 9)
			binary.LittleEndian.PutUint64(b[88:], chunks)
			binary.LittleEndian.PutUint32(b[508:], place.Head(7, 3, 0, 1).Sum(b[:508]))
			fs := xfs.NewMem()
			f := MustSucceed(fs.Open(checkpoint.Name(3), os.O_CREATE|os.O_RDWR))
			MustSucceed(f.Write(b))
			Expect(f.Close()).To(Succeed())
			var err error
			Expect(func() { _, _, err = checkpoint.Read(fs, 3) }).ToNot(Panic())
			Expect(err).To(MatchError(place.ErrCorrupt))
		},
	)
})
