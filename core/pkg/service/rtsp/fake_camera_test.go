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
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/conn"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/gortsplib/v5/pkg/headers"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pion/rtp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sync/errgroup"
)

// frameTicks is the time between two frames, in the RTP clock of video, at 30 frames a
// second.
const frameTicks = 3000

// fakeCamera is an RTSP server that sends the frames that a spec gives it.
type fakeCamera struct {
	server *gortsplib.Server
	stream *gortsplib.ServerStream
	media  *description.Media
	encode func([][]byte) ([]*rtp.Packet, error)
	// filler is a NAL unit that is no part of a picture.
	filler []byte
	port   uint16
	// path and query are those of the last request to describe a stream.
	path, query atomic.Value
	// locations holds the URL that each path redirects to. A spec sets it before a task
	// connects.
	locations map[string]string
	// status is the answer to a request to describe a stream.
	status atomic.Int64
	// logins counts the requests that came with a login.
	logins atomic.Int64
	// user and password are the login that the camera accepts. It asks for none when
	// user is empty.
	user, password string
	timestamp      uint32
	close          func()
}

type cameraConfig struct {
	format         format.Format
	tls            *tls.Config
	user, password string
	port           uint16
}

// newCamera starts a camera on the local host that stops at the end of the spec. It
// listens on a free port when cfg names none.
func newCamera(cfg cameraConfig) *fakeCamera {
	GinkgoHelper()
	c := &fakeCamera{user: cfg.user, password: cfg.password}
	c.status.Store(int64(base.StatusOK))
	c.media = &description.Media{
		Type: description.MediaTypeVideo, Formats: []format.Format{cfg.format},
	}
	switch cfg.format.(type) {
	case *format.H264:
		// A small packet splits a frame of a few hundred bytes.
		e := &rtph264.Encoder{
			PayloadType: 96, PacketizationMode: 1, PayloadMaxSize: 100,
		}
		Expect(e.Init()).To(Succeed())
		c.encode, c.filler = e.Encode, []byte{0x06, 0x05}
	case *format.H265:
		e := &rtph265.Encoder{PayloadType: 96, PayloadMaxSize: 100}
		Expect(e.Init()).To(Succeed())
		c.encode, c.filler = e.Encode, []byte{39 << 1, 0x01, 0x05}
	}
	c.server = &gortsplib.Server{
		Handler:     c,
		RTSPAddress: net.JoinHostPort("127.0.0.1", "0"),
		TLSConfig:   cfg.tls,
		Listen: func(network, _ string) (net.Listener, error) {
			l, err := net.ListenTCP(network, &net.TCPAddr{
				IP: net.IPv4(127, 0, 0, 1), Port: int(cfg.port),
			})
			if err != nil {
				return nil, err
			}
			c.port = portOf(l)
			return l, nil
		},
	}
	Expect(c.server.Start()).To(Succeed())
	c.stream = &gortsplib.ServerStream{
		Server: c.server,
		Desc:   &description.Session{Medias: []*description.Media{c.media}},
	}
	Expect(c.stream.Initialize()).To(Succeed())
	c.close = sync.OnceFunc(func() {
		c.stream.Close()
		c.server.Close()
	})
	DeferCleanup(c.close)
	return c
}

// restart ends the connections of c, waits until t warns, and returns a new H.264
// camera at the same port once it sends its packets to t.
func (c *fakeCamera) restart(ctx context.Context, t task.Task) *fakeCamera {
	GinkgoHelper()
	c.close()
	stat := eventually(ctx, t, status.VariantWarning, "connection to the camera")
	Expect(stat.Details.Running).To(BeTrue())
	next := newCamera(cameraConfig{format: h264Format(), port: c.port})
	next.waitForTask()
	return next
}

// portOf returns the TCP port that l listens on.
func portOf(l net.Listener) uint16 {
	GinkgoHelper()
	addr, ok := l.Addr().(*net.TCPAddr)
	Expect(ok).To(BeTrue())
	return uint16(addr.Port)
}

func (c *fakeCamera) allowed(conn *gortsplib.ServerConn, req *base.Request) bool {
	if len(req.Header["Authorization"]) > 0 {
		c.logins.Add(1)
	}
	return c.user == "" || conn.VerifyCredentials(req, c.user, c.password)
}

func (c *fakeCamera) answer(
	conn *gortsplib.ServerConn,
	req *base.Request,
) (*base.Response, *gortsplib.ServerStream, error) {
	if !c.allowed(conn, req) {
		return &base.Response{StatusCode: base.StatusUnauthorized}, nil,
			liberrors.ErrServerAuth{}
	}
	if s := base.StatusCode(c.status.Load()); s != base.StatusOK {
		return &base.Response{StatusCode: s}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, c.stream, nil
}

// OnDescribe implements gortsplib.ServerHandlerOnDescribe.
func (c *fakeCamera) OnDescribe(
	ctx *gortsplib.ServerHandlerOnDescribeCtx,
) (*base.Response, *gortsplib.ServerStream, error) {
	c.path.Store(ctx.Path)
	c.query.Store(ctx.Query)
	if l, ok := c.locations[ctx.Path]; ok {
		return &base.Response{
			StatusCode: base.StatusMovedPermanently,
			Header:     base.Header{"Location": base.HeaderValue{l}},
		}, nil, nil
	}
	return c.answer(ctx.Conn, ctx.Request)
}

// OnSetup implements gortsplib.ServerHandlerOnSetup.
func (c *fakeCamera) OnSetup(
	ctx *gortsplib.ServerHandlerOnSetupCtx,
) (*base.Response, *gortsplib.ServerStream, error) {
	return c.answer(ctx.Conn, ctx.Request)
}

// OnPlay implements gortsplib.ServerHandlerOnPlay.
func (c *fakeCamera) OnPlay(
	*gortsplib.ServerHandlerOnPlayCtx,
) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// waitForTask returns once the camera sends its packets to a task. It sends packets
// that hold no picture until then.
func (c *fakeCamera) waitForTask() {
	GinkgoHelper()
	sent := c.stream.Stats().OutboundRTPPackets
	Eventually(func(g Gomega) {
		c.sendAt(c.timestamp, [][]byte{c.filler})
		g.Expect(c.stream.Stats().OutboundRTPPackets).To(BeNumerically(">", sent))
	}).WithTimeout(10 * time.Second).Should(Succeed())
}

// packets returns the packets of the frame that units make, at the time ts.
func (c *fakeCamera) packets(ts uint32, units [][]byte) []*rtp.Packet {
	GinkgoHelper()
	pkts := MustSucceed(c.encode(units))
	for _, p := range pkts {
		p.Timestamp = ts
	}
	return pkts
}

func (c *fakeCamera) sendPackets(pkts ...*rtp.Packet) {
	GinkgoHelper()
	for _, p := range pkts {
		Expect(c.stream.WritePacketRTP(c.media, p)).To(Succeed())
	}
}

func (c *fakeCamera) sendAt(ts uint32, units [][]byte) {
	GinkgoHelper()
	c.sendPackets(c.packets(ts, units)...)
}

// send sends the frame that units make.
func (c *fakeCamera) send(units ...[]byte) {
	GinkgoHelper()
	c.timestamp += frameTicks
	c.sendAt(c.timestamp, units)
}

// sendWithout sends the frame that units make without its packet at index lost. A
// negative index counts from the end.
func (c *fakeCamera) sendWithout(lost int, units ...[]byte) {
	GinkgoHelper()
	c.timestamp += frameTicks
	pkts := c.packets(c.timestamp, units)
	Expect(len(pkts)).To(BeNumerically(">", 2))
	if lost < 0 {
		lost += len(pkts)
	}
	c.sendPackets(append(pkts[:lost:lost], pkts[lost+1:]...)...)
}

// newEagerCamera starts a camera for one connection that sends pkts before its answer
// to a request to play, and returns its port. With flood, it waits for flood to close,
// then sends them again and again, and never answers.
func newEagerCamera(
	f format.Format,
	pkts []*rtp.Packet,
	flood <-chan struct{},
) uint16 {
	GinkgoHelper()
	desc := MustSucceed(description.Session{Medias: []*description.Media{{
		Type: description.MediaTypeVideo, Formats: []format.Format{f},
	}}}.Marshal())
	// One write for all of pkts makes them arrive faster than the task reads.
	var video bytes.Buffer
	frames, buf := conn.NewConn(nil, &video), make([]byte, 2048)
	for _, p := range pkts {
		Expect(frames.WriteInterleavedFrame(
			&base.InterleavedFrame{Payload: MustSucceed(p.Marshal())}, buf,
		)).To(Succeed())
	}
	l := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
	var g errgroup.Group
	g.Go(func() error {
		nc, err := l.Accept()
		if err != nil {
			return err
		}
		c := conn.NewConn(bufio.NewReader(nc), nc)
		// An error means that the task closed the connection.
		for {
			req, err := c.ReadRequest()
			if err != nil {
				return nc.Close()
			}
			res := &base.Response{
				StatusCode: base.StatusOK,
				Header:     base.Header{"CSeq": req.Header["CSeq"]},
			}
			if req.Method == base.Describe {
				res.Header["Content-Type"] = base.HeaderValue{"application/sdp"}
				res.Body = desc
			}
			if req.Method == base.Setup {
				res.Header["Transport"] = headers.Transport{
					Protocol:       headers.TransportProtocolTCP,
					InterleavedIDs: &[2]int{0, 1},
				}.Marshal()
			}
			if req.Method == base.Play && flood != nil {
				<-flood
			}
			for more := req.Method == base.Play; more; more = flood != nil {
				if _, err := nc.Write(video.Bytes()); err != nil {
					return nc.Close()
				}
			}
			if err := c.WriteResponse(res); err != nil {
				return nc.Close()
			}
		}
	})
	DeferCleanup(func() { Expect(g.Wait()).To(Succeed()) })
	return portOf(l)
}

// newRefusingCamera starts a camera that refuses every request, and returns its port.
func newRefusingCamera() uint16 {
	GinkgoHelper()
	l := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
	var g errgroup.Group
	g.Go(func() error {
		for {
			nc, err := l.Accept()
			if err != nil {
				return errors.Skip(err, net.ErrClosed)
			}
			c := conn.NewConn(bufio.NewReader(nc), nc)
			if req, err := c.ReadRequest(); err == nil {
				err = c.WriteResponse(&base.Response{
					StatusCode: base.StatusForbidden,
					Header:     base.Header{"CSeq": req.Header["CSeq"]},
				})
				if err != nil {
					return errors.Combine(err, nc.Close())
				}
			}
			if err := nc.Close(); err != nil {
				return err
			}
		}
	})
	DeferCleanup(func() {
		Expect(l.Close()).To(Succeed())
		Expect(g.Wait()).To(Succeed())
	})
	return portOf(l)
}
