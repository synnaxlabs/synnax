// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pion/rtp"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const livePath = "/live"

// The parameter sets are real, because the server reads the size of the video from
// them. The pictures are not: no part of the Core decodes one.
var (
	h264SPS = []byte{
		0x67, 0x42, 0xc0, 0x28, 0xd9, 0x00, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00,
		0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20,
	}
	h264PPS       = []byte{0x68, 0xcb, 0x8c, 0xb2}
	h264Delimiter = []byte{0x09, 0xf0}
	h265VPS       = []byte{
		0x40, 0x01, 0x0c, 0x01, 0xff, 0xff, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0x90,
		0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00, 0x78, 0x99, 0x98, 0x09,
	}
	h265SPS = []byte{
		0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0x90, 0x00, 0x00, 0x03,
		0x00, 0x00, 0x03, 0x00, 0x78, 0xa0, 0x03, 0xc0, 0x80, 0x10, 0xe5, 0x96, 0x66,
		0x69, 0x24, 0xca, 0xe0, 0x10, 0x00, 0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03,
		0x01, 0xe0, 0x80,
	}
	h265PPS = []byte{0x44, 0x01, 0xc1, 0x72, 0xb4, 0x62, 0x40}
)

// picture returns a NAL unit with header that starts a frame and spans several packets.
// Its bytes hold id, so that a spec can tell two apart.
func picture(id byte, header ...byte) []byte {
	return append(append(header, 0x80), bytes.Repeat([]byte{id}, 400)...)
}

func h264Key(id byte) []byte   { return picture(id, 0x65) }
func h264Delta(id byte) []byte { return picture(id, 0x41) }

// annexB returns the bytes that a video channel holds for a frame of units.
func annexB(units ...[]byte) []byte {
	var out []byte
	for _, u := range units {
		out = append(append(out, 0, 0, 0, 1), u...)
	}
	return out
}

func h264KeySample(id byte) telem.VideoSample {
	return telem.VideoSample{
		Data:     annexB(h264SPS, h264PPS, h264Key(id)),
		Codec:    telem.VideoCodecH264,
		Keyframe: true,
	}
}

func h264DeltaSample(id byte) telem.VideoSample {
	return telem.VideoSample{
		Data: annexB(h264Delta(id)), Codec: telem.VideoCodecH264,
	}
}

func h264Format() *format.H264 {
	return &format.H264{
		PayloadTyp: 96, SPS: h264SPS, PPS: h264PPS, PacketizationMode: 1,
	}
}

var _ = Describe("Read task", func() {
	// read runs a read task of livePath on the camera at port and returns what it
	// writes.
	read := func(
		ctx context.Context,
		port uint16,
		f driver.Factory,
		edits ...func(*camera.Camera),
	) (task.Task, viewer) {
		GinkgoHelper()
		ch := createStored(ctx, telem.VideoT)
		rackKey := createRack(ctx)
		c := createCamera(
			ctx, rackKey, port, append(edits, withRead(livePath, ch))...,
		)
		v := view(ctx, ch)
		t := newTask(ctx, rackKey, readTaskType, rtsp.ReadConfig{
			AutoStart: true, Device: &c.Key, Path: livePath,
		})
		boot(ctx, f, t)
		return t, v
	}

	Describe("Frames", func() {
		var cam *fakeCamera
		BeforeEach(func() { cam = newCamera(cameraConfig{format: h264Format()}) })

		It("Should write each frame as one sample", func(ctx SpecContext) {
			t, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.send(h264Delta(2))
			cam.send(h264Delta(3))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264DeltaSample(2)))
			Expect(v.next()).To(Equal(h264DeltaSample(3)))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
		})

		It("Should keep every slice of a frame in one sample", func(ctx SpecContext) {
			second := append([]byte{0x65, 0x40}, bytes.Repeat([]byte{7}, 300)...)
			_, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1), second)
			Expect(v.next().Data).
				To(Equal(annexB(h264SPS, h264PPS, h264Key(1), second)))
		})

		It("Should start a keyframe with the parameter sets the camera sends", func(
			ctx SpecContext,
		) {
			pps := []byte{0x68, 0xce, 0x3c, 0x80}
			_, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Delimiter, cam.filler, h264SPS, pps, h264Key(1))
			Expect(v.next().Data).
				To(Equal(annexB(h264SPS, pps, cam.filler, h264Key(1))))
			By("Keeping them for a later keyframe that has none")
			cam.send(h264Key(2))
			Expect(v.next().Data).To(Equal(annexB(h264SPS, pps, h264Key(2))))
		})

		It("Should skip the frames before the first keyframe with no warning", func(
			ctx SpecContext,
		) {
			t, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Delta(1))
			cam.send(h264Key(2))
			Expect(v.next()).To(Equal(h264KeySample(2)))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		})

		DescribeTable("Should skip to the next keyframe after a lost packet",
			func(ctx SpecContext, lost int) {
				t, v := read(ctx, cam.port, newFactory(
					rtsp.FactoryConfig{SkipHold: 500 * time.Millisecond},
				))
				cam.waitForTask()
				cam.send(h264Key(1))
				cam.sendWithout(lost, h264Delta(2))
				cam.send(h264Delta(3))
				cam.send(h264Key(4))
				cam.send(h264Delta(5))
				Expect(v.next()).To(Equal(h264KeySample(1)))
				Expect(v.next()).To(Equal(h264KeySample(4)))
				Expect(v.next()).To(Equal(h264DeltaSample(5)))
				stat := eventually(
					ctx, t, status.VariantWarning, "left out a part of the stream",
				)
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Message).To(ContainSubstring("frame"))
				By("Clearing the warning once the stream holds")
				eventually(ctx, t, status.VariantSuccess, "")
			},
			Entry("at the start of a frame", 0),
			Entry("inside a frame", 2),
			Entry("at the end of a frame", -1),
		)

		It("Should skip a keyframe that lost a packet", func(ctx SpecContext) {
			_, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.sendWithout(2, h264Key(2))
			cam.send(h264Delta(3))
			cam.send(h264Key(4))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264KeySample(4)))
		})

		It("Should skip a keyframe that lost its first slice", func(ctx SpecContext) {
			second := append([]byte{0x65, 0x40}, bytes.Repeat([]byte{7}, 300)...)
			_, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.sendWithout(0, h264Key(2), second)
			cam.send(h264Key(3))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264KeySample(3)))
		})

		It("Should skip a keyframe with a part that does not follow the format", func(
			ctx SpecContext,
		) {
			t, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.timestamp += frameTicks
			second := append([]byte{0x65, 0x40}, bytes.Repeat([]byte{7}, 300)...)
			pkts := cam.packets(cam.timestamp, [][]byte{h264Key(2), second})
			starts := 0
			for _, p := range pkts {
				if p.Payload[1]&0x80 == 0 {
					continue
				}
				// The second slice loses the bit that marks its first fragment.
				if starts++; starts == 2 {
					p.Payload[1] &^= 0x80
				}
			}
			Expect(starts).To(Equal(2))
			cam.sendPackets(pkts...)
			cam.send(h264Delta(3))
			cam.send(h264Key(4))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264KeySample(4)))
			eventually(ctx, t, status.VariantWarning, "left out a part of the stream")
		})

		It("Should rest while no frame arrives after a loss", func(ctx SpecContext) {
			t, _ := read(ctx, cam.port, newFactory(rtsp.FactoryConfig{
				KeyframeTimeout: 200 * time.Millisecond,
				SkipHold:        300 * time.Millisecond,
			}))
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.sendWithout(2, h264Delta(2))
			eventually(ctx, t, status.VariantWarning, "keyframe interval")
			// A task that does not rest allocates a timer on each turn of its loop.
			allocations := func() uint64 {
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				return stats.Mallocs
			}
			time.Sleep(300 * time.Millisecond)
			before := allocations()
			time.Sleep(300 * time.Millisecond)
			Expect(allocations() - before).To(BeNumerically("<", 50_000))
		})

		It("Should warn while no keyframe arrives", func(ctx SpecContext) {
			t, v := read(ctx, cam.port, newFactory(
				rtsp.FactoryConfig{KeyframeTimeout: 300 * time.Millisecond},
			))
			cam.waitForTask()
			stat := eventually(ctx, t, status.VariantWarning, "keyframe interval")
			Expect(stat.Message).To(Equal("No keyframe for 300ms"))
			Expect(stat.Details.Running).To(BeTrue())
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
		})

		It("Should stop on a stream with B-frames", func(ctx SpecContext) {
			t, _ := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			start := cam.timestamp
			for i, at := range []uint32{3, 1, 2, 6, 4, 5} {
				cam.sendAt(start+at*frameTicks, [][]byte{h264Delta(byte(i))})
			}
			stat := eventually(ctx, t, status.VariantError, "Turn off B-frames")
			Expect(stat.Details.Running).To(BeFalse())
		})

		It("Should continue when the camera corrects its clock", func(ctx SpecContext) {
			_, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.timestamp -= 3 * frameTicks
			cam.send(h264Delta(2))
			cam.send(h264Delta(3))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264DeltaSample(2)))
			Expect(v.next()).To(Equal(h264DeltaSample(3)))
		})
	})

	Describe("Saving", func() {
		const start = 10 * telem.HourTS
		var (
			cam *fakeCamera
			ch  channel.Channel
			v   viewer
			t   task.Task
			// now is the clock of the Core.
			now *atomic.Int64
			f   driver.Factory
		)
		setNow := func(ts telem.TimeStamp) { now.Store(int64(ts)) }
		BeforeEach(func(ctx SpecContext) {
			cam = newCamera(cameraConfig{format: h264Format()})
			ch = createStored(ctx, telem.VideoT)
			v = view(ctx, ch)
			now = new(atomic.Int64)
			setNow(start)
			f = newFactory(rtsp.FactoryConfig{
				Now: func() telem.TimeStamp { return telem.TimeStamp(now.Load()) },
			})
		})
		// create stores a task that reads cam to ch, after edit.
		create := func(ctx SpecContext, edit func(*rtsp.ReadConfig)) {
			GinkgoHelper()
			rackKey := createRack(ctx)
			c := createCamera(ctx, rackKey, cam.port, withRead(livePath, ch))
			cfg := rtsp.ReadConfig{AutoStart: true, Device: &c.Key, Path: livePath}
			edit(&cfg)
			t = newTask(ctx, rackKey, readTaskType, cfg)
		}
		saving := func(*rtsp.ReadConfig) {}

		It("Should store each frame with the time that it arrived", func(
			ctx SpecContext,
		) {
			create(ctx, saving)
			configured := boot(ctx, f, t)
			cam.waitForTask()
			for i, unit := range [][]byte{h264Key(1), h264Delta(2), h264Delta(3)} {
				arrival := start + telem.TimeStamp(i)*telem.SecondTS
				setNow(arrival)
				cam.send(unit)
				_, at := v.nextTimed()
				Expect(at).To(Equal(arrival))
			}
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, times := stored(ctx, ch)
			Expect(samples).To(Equal([]telem.VideoSample{
				h264KeySample(1), h264DeltaSample(2), h264DeltaSample(3),
			}))
			Expect(times).To(Equal([]telem.TimeStamp{
				start, start + telem.SecondTS, start + 2*telem.SecondTS,
			}))
		})

		It("Should keep the time of a frame that waits for a busy task", func(
			ctx SpecContext,
		) {
			// The task reads the clock once as a frame arrives, and once more as it
			// takes the frame. The second read of the first frame holds the task.
			var (
				reads atomic.Int64
				held  = make(chan struct{})
			)
			create(ctx, saving)
			boot(ctx, newFactory(rtsp.FactoryConfig{Now: func() telem.TimeStamp {
				if reads.Add(1) == 2 {
					<-held
				}
				return telem.TimeStamp(now.Load())
			}}), t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Eventually(reads.Load).Should(Equal(int64(2)))
			setNow(start + telem.SecondTS)
			cam.send(h264Delta(2))
			Eventually(reads.Load).Should(Equal(int64(3)))
			setNow(start + 5*telem.SecondTS)
			close(held)
			_, first := v.nextTimed()
			Expect(first).To(Equal(start))
			_, second := v.nextTimed()
			Expect(second).To(Equal(start + telem.SecondTS))
		})

		It("Should store frames that arrive at one time", func(ctx SpecContext) {
			create(ctx, saving)
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			cam.send(h264Delta(2))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(v.next()).To(Equal(h264DeltaSample(2)))
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, times := stored(ctx, ch)
			Expect(samples).To(HaveLen(2))
			Expect(times).To(Equal([]telem.TimeStamp{start, start + 1}))
		})

		It("Should store the frames after the clock of the Core goes back", func(
			ctx SpecContext,
		) {
			create(ctx, saving)
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			By("Continuing after the last frame while the clock is behind")
			setNow(start - telem.HourTS)
			cam.send(h264Delta(2))
			_, at := v.nextTimed()
			Expect(at).To(Equal(start + 1))
			stat := eventually(ctx, t, status.VariantWarning, "Core clock went back")
			Expect(stat.Details.Running).To(BeTrue())
			By("Clearing the warning once the clock catches up")
			setNow(start + telem.SecondTS)
			cam.send(h264Delta(3))
			_, at = v.nextTimed()
			Expect(at).To(Equal(start + telem.SecondTS))
			eventually(ctx, t, status.VariantSuccess, "")
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, _ := stored(ctx, ch)
			Expect(samples).To(Equal([]telem.VideoSample{
				h264KeySample(1), h264DeltaSample(2), h264DeltaSample(3),
			}))
		})

		It("Should give no warning for a small correction of the clock", func(
			ctx SpecContext,
		) {
			create(ctx, saving)
			boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			setNow(start - telem.SecondTS/2)
			cam.send(h264Delta(2))
			Expect(v.next()).To(Equal(h264DeltaSample(2)))
			Expect(taskStatus(ctx, t).Variant).To(Equal(status.VariantSuccess))
		})

		It("Should store a keyframe first after a restart with the clock behind", func(
			ctx SpecContext,
		) {
			create(ctx, saving)
			before := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(before.Stop(ctx)).To(Succeed())
			setNow(start - telem.HourTS)
			after := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Delta(2))
			cam.send(h264Key(3))
			Expect(v.next()).To(Equal(h264KeySample(3)))
			Expect(after.Stop(ctx)).To(Succeed())
			samples, times := stored(ctx, ch)
			Expect(samples).To(Equal([]telem.VideoSample{
				h264KeySample(1), h264KeySample(3),
			}))
			Expect(times).To(Equal([]telem.TimeStamp{start, start + 1}))
		})

		// restart ends the connection of cam, and waits until t reads a new camera at
		// the same port.
		restart := func(ctx SpecContext) {
			GinkgoHelper()
			cam.close()
			stat := eventually(
				ctx,
				t,
				status.VariantWarning,
				"connection to the camera",
			)
			Expect(stat.Details.Running).To(BeTrue())
			cam = newCamera(cameraConfig{format: h264Format(), port: cam.port})
			cam.waitForTask()
		}

		It("Should end the recording while the camera is away", func(ctx SpecContext) {
			create(ctx, saving)
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			first := v.nextDomain()
			cam.send(h264Delta(2))
			Expect(v.nextDomain()).To(Equal(first))
			restart(ctx)
			setNow(start + telem.HourTS)
			cam.send(h264Key(3))
			Expect(v.nextDomain()).To(BeNumerically(">", first))
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, times := stored(ctx, ch)
			Expect(samples).To(Equal([]telem.VideoSample{
				h264KeySample(1), h264DeltaSample(2), h264KeySample(3),
			}))
			Expect(times).To(Equal([]telem.TimeStamp{
				start, start + 1, start + telem.HourTS,
			}))
		})

		It("Should keep streaming after the camera is away with data saving off", func(
			ctx SpecContext,
		) {
			create(ctx, func(cfg *rtsp.ReadConfig) { cfg.DataSavingDisabled = true })
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			restart(ctx)
			cam.send(h264Key(2))
			Expect(v.next()).To(Equal(h264KeySample(2)))
			eventually(ctx, t, status.VariantSuccess, "")
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, _ := stored(ctx, ch)
			Expect(samples).To(BeEmpty())
		})

		It("Should stream through a full disk, and store again once it has room", func(
			ctx SpecContext,
		) {
			setFull := func(full bool) {
				GinkgoHelper()
				disk.full.Store(full)
				Eventually(diskFull).WithTimeout(15 * time.Second).Should(Equal(full))
			}
			DeferCleanup(setFull, false)
			create(ctx, saving)
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			setFull(true)
			cam.send(h264Delta(2))
			Expect(v.next()).To(Equal(h264DeltaSample(2)))
			setFull(false)
			cam.send(h264Delta(3))
			Expect(v.next()).To(Equal(h264DeltaSample(3)))
			Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, _ := stored(ctx, ch)
			Expect(samples).To(Equal([]telem.VideoSample{
				h264KeySample(1), h264DeltaSample(3),
			}))
		})

		It("Should stream and store nothing with data saving off", func(
			ctx SpecContext,
		) {
			create(ctx, func(cfg *rtsp.ReadConfig) { cfg.DataSavingDisabled = true })
			configured := boot(ctx, f, t)
			cam.waitForTask()
			cam.send(h264Key(1))
			sample, at := v.nextTimed()
			Expect(sample).To(Equal(h264KeySample(1)))
			Expect(at).To(Equal(start))
			Expect(configured.Stop(ctx)).To(Succeed())
			samples, _ := stored(ctx, ch)
			Expect(samples).To(BeEmpty())
		})
	})

	It("Should write the frames of an H.265 camera", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: &format.H265{
			PayloadTyp: 96, VPS: h265VPS, SPS: h265SPS, PPS: h265PPS,
		}})
		key, delta := picture(1, 19<<1, 0x01), picture(2, 1<<1, 0x01)
		_, v := read(ctx, cam.port, newFactory())
		cam.waitForTask()
		cam.send(key)
		cam.send(delta)
		Expect(v.next()).To(Equal(telem.VideoSample{
			Data:     annexB(h265VPS, h265SPS, h265PPS, key),
			Codec:    telem.VideoCodecH265,
			Keyframe: true,
		}))
		Expect(v.next()).To(Equal(telem.VideoSample{
			Data: annexB(delta), Codec: telem.VideoCodecH265,
		}))
	})

	It("Should warn when a keyframe has no parameter sets", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{
			format: &format.H264{PayloadTyp: 96, PacketizationMode: 1},
		})
		t, v := read(ctx, cam.port, newFactory())
		cam.waitForTask()
		cam.send(h264Key(1))
		eventually(ctx, t, status.VariantWarning, "without the settings")
		cam.send(h264SPS, h264PPS, h264Key(2))
		Expect(v.next()).To(Equal(h264KeySample(2)))
	})

	It("Should stop on a stream with no H.264 or H.265 video", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: &format.VP8{PayloadTyp: 96}})
		t, _ := read(ctx, cam.port, newFactory())
		stat := eventually(ctx, t, status.VariantError, "has no H.264 or H.265 video")
		Expect(stat.Details.Running).To(BeFalse())
	})

	Describe("Login", func() {
		var cam *fakeCamera
		BeforeEach(func() {
			cam = newCamera(cameraConfig{
				format: h264Format(), user: "viewer", password: "p@ss:/word",
			})
		})

		It("Should log in with the password of the camera", func(ctx SpecContext) {
			_, v := read(
				ctx, cam.port, newFactory(), withLogin(ctx, "p@ss:/word"),
			)
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
		})

		It("Should stop after one refused login", func(ctx SpecContext) {
			t, _ := read(ctx, cam.port, newFactory(), withLogin(ctx, "wrong"))
			stat := eventually(ctx, t, status.VariantError, "refused the user name")
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Description).ToNot(ContainSubstring("wrong"))
			Expect(cam.logins.Load()).To(Equal(int64(1)))
		})

		DescribeTable("Should send no login to another address",
			func(ctx SpecContext, scheme string) {
				other := newCamera(cameraConfig{
					format: h264Format(), user: "viewer", password: "p@ss:/word",
				})
				address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(other.port)))
				cam.locations = map[string]string{
					livePath: scheme + "://" + address + livePath,
				}
				t, _ := read(ctx, cam.port, newFactory(), withLogin(ctx, "p@ss:/word"))
				stat := eventually(
					ctx,
					t,
					status.VariantError,
					"sends the task to "+address,
				)
				Expect(stat.Details.Running).To(BeFalse())
				Expect(other.path.Load()).To(BeNil())
				Expect(other.logins.Load()).To(BeZero())
			},
			Entry("in plain text", "rtsp"),
			Entry("over TLS", "rtsps"),
		)

		It("Should try again when a camera redirects with no end", func(
			ctx SpecContext,
		) {
			address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(cam.port)))
			cam.locations = map[string]string{livePath: "rtsp://" + address + livePath}
			t, _ := read(ctx, cam.port, newFactory(), withLogin(ctx, "p@ss:/word"))
			stat := eventually(ctx, t, status.VariantWarning, "again and again")
			Expect(stat.Details.Running).To(BeTrue())
		})

		It("Should follow a camera to another path", func(ctx SpecContext) {
			address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(cam.port)))
			cam.locations = map[string]string{livePath: "rtsp://" + address + "/moved"}
			_, v := read(ctx, cam.port, newFactory(), withLogin(ctx, "p@ss:/word"))
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			Expect(cam.path.Load()).To(Equal("/moved"))
		})

		It("Should ask for a login when the camera has none", func(ctx SpecContext) {
			t, _ := read(ctx, cam.port, newFactory())
			stat := eventually(
				ctx,
				t,
				status.VariantError,
				"needs a login. Set the user name",
			)
			Expect(stat.Details.Running).To(BeFalse())
		})
	})

	It("Should read a camera over TLS", func(ctx SpecContext) {
		https := httptest.NewUnstartedServer(nil)
		https.StartTLS()
		DeferCleanup(https.Close)
		cam := newCamera(cameraConfig{format: h264Format(), tls: https.TLS})
		ca := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Camera CA"},
			Pem: string(pem.EncodeToMemory(&pem.Block{
				Type: "CERTIFICATE", Bytes: https.Certificate().Raw,
			})),
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Certificate.NewWriter(tx).Create(ctx, &ca, nil)
		})).To(Succeed())
		_, v := read(ctx, cam.port, newFactory(), func(c *camera.Camera) {
			c.Transport = xtls.Transport{Variant: xtls.TLSTransport{TLS: xtls.TLS{
				ServerTrust: xtls.ServerTrust{
					Variant: xtls.CertificateAuthorityServerTrust{
						Certificate: ca.Base().Key,
					},
				},
			}}}
		})
		cam.waitForTask()
		cam.send(h264Key(1))
		Expect(v.next()).To(Equal(h264KeySample(1)))
	})

	Describe("Connection", func() {
		// video returns the packets of a keyframe and count frames after it.
		video := func(count int) []*rtp.Packet {
			GinkgoHelper()
			e := &rtph264.Encoder{PayloadType: 96, PacketizationMode: 1}
			Expect(e.Init()).To(Succeed())
			pkts := MustSucceed(e.Encode([][]byte{h264Key(0)}))
			for i := range count {
				next := MustSucceed(e.Encode([][]byte{h264Delta(byte(i))}))
				for _, p := range next {
					p.Timestamp = uint32(i+1) * frameTicks
				}
				pkts = append(pkts, next...)
			}
			return pkts
		}

		It("Should read a camera that sends video before it answers", func(
			ctx SpecContext,
		) {
			_, v := read(
				ctx,
				newEagerCamera(h264Format(), video(100), nil),
				newFactory(),
			)
			Expect(v.next()).To(Equal(h264KeySample(0)))
			for i := range byte(100) {
				Expect(v.next()).To(Equal(h264DeltaSample(i)))
			}
		})

		It("Should write large frames that together pass the size of its buffer", func(
			ctx SpecContext,
		) {
			const count, size = 6, 4 << 20
			large := func(id byte) []byte {
				return append(h264Key(id), bytes.Repeat([]byte{id | 0x80}, size)...)
			}
			e := &rtph264.Encoder{PayloadType: 96, PacketizationMode: 1}
			Expect(e.Init()).To(Succeed())
			var pkts []*rtp.Packet
			for i := range count {
				next := MustSucceed(e.Encode([][]byte{large(byte(i))}))
				for _, p := range next {
					p.Timestamp = uint32(i) * frameTicks
				}
				pkts = append(pkts, next...)
			}
			_, v := read(ctx, newEagerCamera(h264Format(), pkts, nil), newFactory())
			for i := range byte(count) {
				// Equal would print megabytes on a failure.
				want := annexB(h264SPS, h264PPS, large(i))
				Expect(bytes.Equal(v.next().Data, want)).To(BeTrue(), "frame %d", i)
			}
		})

		It("Should stop while the camera sends more than the task reads", func(
			ctx SpecContext,
		) {
			flood := make(chan struct{})
			_, v := read(
				ctx,
				newEagerCamera(h264Format(), video(100), flood),
				newFactory(),
			)
			close(flood)
			Expect(v.next()).To(Equal(h264KeySample(0)))
		})

		DescribeTable("Should try again when the camera accepts and never answers",
			func(ctx SpecContext, edits ...func(*camera.Camera)) {
				l := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
				t, _ := read(ctx, portOf(l), newFactory(
					rtsp.FactoryConfig{Timeout: 300 * time.Millisecond},
				), edits...)
				stat := eventually(
					ctx, t, status.VariantWarning, "The connection to the camera",
				)
				Expect(stat.Details.Running).To(BeTrue())
			},
			Entry("over plaintext"),
			Entry("over TLS", withUncheckedTLS),
		)

		It("Should connect again after the camera restarts", func(ctx SpecContext) {
			cam := newCamera(cameraConfig{format: h264Format()})
			t, v := read(ctx, cam.port, newFactory())
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
			cam.close()
			stat := eventually(
				ctx,
				t,
				status.VariantWarning,
				"connection to the camera",
			)
			Expect(stat.Details.Running).To(BeTrue())
			cam = newCamera(cameraConfig{format: h264Format(), port: cam.port})
			cam.waitForTask()
			cam.send(h264Delta(2))
			cam.send(h264Key(3))
			Expect(v.next()).To(Equal(h264KeySample(3)))
			eventually(ctx, t, status.VariantSuccess, "")
		})

		It("Should try again while the camera has no such stream", func(
			ctx SpecContext,
		) {
			cam := newCamera(cameraConfig{format: h264Format()})
			cam.status.Store(int64(base.StatusNotFound))
			t, v := read(ctx, cam.port, newFactory())
			stat := eventually(ctx, t, status.VariantWarning, "no stream at /live")
			Expect(stat.Details.Running).To(BeTrue())
			cam.status.Store(int64(base.StatusOK))
			cam.waitForTask()
			cam.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
		})

		It("Should use an edited address for the next connection", func(
			ctx SpecContext,
		) {
			before := newCamera(cameraConfig{format: h264Format()})
			after := newCamera(cameraConfig{format: h264Format()})
			key := uuid.New()
			_, v := read(ctx, before.port, newFactory(), func(c *camera.Camera) {
				c.Key = key
			})
			before.waitForTask()
			editCamera(ctx, key, "address", map[string]any{
				"host": "127.0.0.1", "port": after.port,
			})
			before.close()
			after.waitForTask()
			after.send(h264Key(1))
			Expect(v.next()).To(Equal(h264KeySample(1)))
		})

		It("Should ask for the path with its query", func(ctx SpecContext) {
			cam := newCamera(cameraConfig{format: h264Format()})
			ch := createStored(ctx, telem.VideoT)
			rackKey := createRack(ctx)
			path := "/cam/realmonitor?channel=1&subtype=0"
			c := createCamera(ctx, rackKey, cam.port, withRead(path, ch))
			boot(ctx, newFactory(), newTask(
				ctx, rackKey, readTaskType, rtsp.ReadConfig{
					AutoStart: true, Device: &c.Key, Path: path,
				},
			))
			cam.waitForTask()
			Expect(cam.path.Load()).To(Equal("/cam/realmonitor"))
			Expect(cam.query.Load()).To(Equal("channel=1&subtype=0"))
		})
	})

	It("Should wait for the start command with no auto start", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: h264Format()})
		ch := createStored(ctx, telem.VideoT)
		rackKey := createRack(ctx)
		c := createCamera(ctx, rackKey, cam.port, withRead(livePath, ch))
		t := newTask(ctx, rackKey, readTaskType, rtsp.ReadConfig{
			Device: &c.Key, Path: livePath,
		})
		configured := boot(ctx, newFactory(), t)
		Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
		Expect(configured.Exec(ctx, task.Command{
			Task: t.Key, Type: "start", Key: "cmd-1",
		})).To(Succeed())
		cam.waitForTask()
		Expect(taskStatus(ctx, t).Details.Running).To(BeTrue())
		Expect(configured.Exec(ctx, task.Command{
			Task: t.Key, Type: "stop", Key: "cmd-2",
		})).To(Succeed())
		Expect(taskStatus(ctx, t).Details.Running).To(BeFalse())
	})

	DescribeTable("Should refuse a config that cannot run",
		func(
			ctx SpecContext,
			edit func(ctx context.Context, cfg *rtsp.ReadConfig),
			message string,
		) {
			rackKey := createRack(ctx)
			c := createCamera(
				ctx, rackKey, 554, withRead(livePath, createStored(ctx, telem.VideoT)),
			)
			cfg := rtsp.ReadConfig{Device: &c.Key, Path: livePath}
			edit(ctx, &cfg)
			t := newTask(ctx, rackKey, readTaskType, cfg)
			Expect(newFactory().ConfigureTask(ctx, t, "cmd-1")).Error().
				To(MatchError(ContainSubstring(message)))
			stat := taskStatus(ctx, t)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Details.Cmd).To(Equal("cmd-1"))
		},
		Entry("with no camera", func(_ context.Context, cfg *rtsp.ReadConfig) {
			cfg.Device = nil
		}, "device: the task names no camera"),
		Entry("with a deleted camera", func(_ context.Context, cfg *rtsp.ReadConfig) {
			cfg.Device = new(camera.Key{1})
		}, "does not exist"),
		Entry("with a camera of another rack", func(
			ctx context.Context,
			cfg *rtsp.ReadConfig,
		) {
			cfg.Device = new(createCamera(ctx, createRack(ctx), 554).Key)
		}, "is on another rack"),
		Entry("with no path", func(_ context.Context, cfg *rtsp.ReadConfig) {
			cfg.Path = ""
		}, "path: the task names no stream"),
		Entry("with a path the camera does not bind", func(
			_ context.Context,
			cfg *rtsp.ReadConfig,
		) {
			cfg.Path = "/other"
		}, "has no channel for /other"),
		Entry("with a channel of another type", func(
			ctx context.Context,
			cfg *rtsp.ReadConfig,
		) {
			ch := createStored(ctx, telem.BytesT)
			editCamera(ctx, *cfg.Device, "reads", []camera.Read{{
				Key: livePath, Path: livePath, Channel: ch.Key(),
			}})
		}, "needs a video channel"),
		Entry("with a channel that stores no samples", func(
			ctx context.Context,
			cfg *rtsp.ReadConfig,
		) {
			ch := createVirtual(ctx, telem.VideoT)
			editCamera(ctx, *cfg.Device, "reads", []camera.Read{{
				Key: livePath, Path: livePath, Channel: ch.Key(),
			}})
		}, "needs a channel that stores its samples"),
	)
})
