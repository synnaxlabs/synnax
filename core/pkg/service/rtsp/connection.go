// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	"github.com/pion/rtp"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/semaphore"
)

const (
	defaultPort       = 554
	defaultSecurePort = 322
	// frameBuffer is the count of frames that a connection holds for a busy task. A
	// full buffer stops the reads, and the camera then drops frames itself.
	frameBuffer = 32
	// frameBufferBytes bounds the size of the same frames. It holds any one frame,
	// since the library refuses a frame over 8 MiB.
	frameBufferBytes = 16 << 20
	// maxDials bounds the connections that one client opens. The library opens one for
	// each redirect, with no limit of its own.
	maxDials = 10
)

// cameras reads the cameras that tasks connect to, with their secrets and certificates.
type cameras struct {
	db      *gorp.DB
	cameras *camera.Service
	secrets *secret.Service
	certs   *certificate.Service
}

// connection is what a client needs to connect to one camera.
type connection struct {
	tls    *tls.Config
	user   *url.Userinfo
	scheme string
	host   string
}

// connection returns the connection to the stored camera with key.
func (c cameras) connection(ctx context.Context, key camera.Key) (connection, error) {
	var conn connection
	err := c.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var found camera.Camera
		if err := c.cameras.NewRetrieve().
			Where(camera.MatchKeys(key)).
			Entry(&found).
			Exec(ctx, snap); err != nil {
			return err
		}
		var err error
		if conn, err = c.dial(ctx, snap, found); err != nil {
			return err
		}
		conn.user, err = userOf(found, c.secrets.Lookup(ctx, snap))
		return err
	})
	if err != nil {
		return connection{}, err
	}
	return conn, nil
}

// userOf returns the login of cam with the password from lookup, or nil when cam needs
// none.
func userOf(cam camera.Camera, lookup secret.Lookup) (*url.Userinfo, error) {
	auth, ok := cam.Auth.Variant.(camera.UsernameAuth)
	if !ok {
		return nil, nil
	}
	if auth.Password == nil {
		return url.User(auth.Username), nil
	}
	password, err := lookup(*auth.Password)
	if err != nil {
		return nil, err
	}
	return url.UserPassword(auth.Username, string(password)), nil
}

// dial returns the connection to cam with no credentials.
func (c cameras) dial(
	ctx context.Context,
	snap gorp.Snapshot,
	cam camera.Camera,
) (connection, error) {
	var (
		conn = connection{scheme: "rtsp"}
		port = uint16(defaultPort)
	)
	switch t := cam.Transport.Variant.(type) {
	case xtls.PlaintextTransport:
	case xtls.TLSTransport:
		conn.scheme, port = "rtsps", defaultSecurePort
		var err error
		if conn.tls, err = xtls.ClientConfig(ctx, snap, c.certs, t.TLS); err != nil {
			return connection{}, err
		}
	default:
		return connection{}, errors.Newf("unknown transport %T", t)
	}
	if cam.Address.Port != nil {
		port = *cam.Address.Port
	}
	conn.host = net.JoinHostPort(cam.Address.Host, strconv.Itoa(int(port)))
	return conn, nil
}

// open starts a client of c and returns it with the URL of path. RTSP runs over TCP,
// which the network does not reorder or drop. The client closes when ctx ends or when
// the caller closes it, which it must.
func (c connection) open(
	ctx context.Context,
	path string,
	timeout time.Duration,
) (*gortsplib.Client, *base.URL, error) {
	u, err := base.ParseURL(c.scheme + "://" + c.host + path)
	if err != nil {
		return nil, nil, err
	}
	u.User = c.user
	guard := &dialGuard{host: c.host}
	client := &gortsplib.Client{
		Scheme:      u.Scheme,
		Host:        u.Host,
		DialContext: guard.wrap((&net.Dialer{}).DialContext),
		// With only a config, the client gives the handshake no deadline and cannot
		// close during it.
		DialTLSContext: guard.wrap((&tls.Dialer{Config: c.tls}).DialContext),
		Protocol:       new(gortsplib.ProtocolTCP),
		ReadTimeout:    timeout,
		WriteTimeout:   timeout,
		UserAgent:      "synnax",
		// The assembler finds the losses itself, and these log to stderr by default.
		OnTransportSwitch: func(error) {},
		OnPacketsLost:     func(uint64) {},
		OnDecodeError:     func(error) {},
	}
	if err := client.Start(); err != nil {
		return nil, nil, err
	}
	context.AfterFunc(ctx, client.Close)
	return client, u, nil
}

type dialFunc = func(ctx context.Context, network, address string) (net.Conn, error)

// dialGuard limits the connections of one client. The library follows a redirect to any
// address and logs in there with the login of the camera.
type dialGuard struct {
	// host is the only address that the client connects to.
	host  string
	dials int
}

// wrap returns dial with the limits of g. The client must not call the functions that
// one guard returns at the same time.
func (g *dialGuard) wrap(dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if !strings.EqualFold(address, g.host) {
			return nil, driver.Failure{
				Message: "Camera moved the stream",
				Description: fmt.Sprintf(
					"The camera at %s sends the task to %s, and Synnax does not send "+
						"the login of a camera to another address. If you trust the "+
						"new address, set it on the camera device, then start the "+
						"task again.",
					g.host, address,
				),
			}
		}
		if g.dials++; g.dials > maxDials {
			return nil, temporary(fmt.Sprintf(
				"The camera at %s redirects the stream again and again. Check the "+
					"path of the stream in the manual or the web page of the camera.",
				g.host,
			))
		}
		return dial(ctx, network, address)
	}
}

// stream is a connection to a camera that plays one path.
type stream struct {
	client *gortsplib.Client
	// frames holds the results of the assembler that a task must act on.
	frames chan result
	// room holds the free bytes of frames.
	room *semaphore.Weighted
	// ended closes when the connection ends. err is then its error.
	ended chan struct{}
	err   error
	// quit closes when the task no longer reads frames.
	quit chan struct{}
	stop context.CancelFunc
	once sync.Once
}

// play connects with c and starts the stream at path, whose frames get their times from
// clock. No other stream may use clock until this one closes. Its error, and that of
// the stream, is a driver.Failure for a cause that the user can fix, and matches
// driver.ErrTemporary for one that can clear on its own. The caller must close the
// stream.
func (c connection) play(
	ctx context.Context,
	path string,
	timeout time.Duration,
	clock *telem.MonoClock,
) (_ *stream, err error) {
	runCtx, stop := context.WithCancel(ctx)
	client, u, err := c.open(runCtx, path, timeout)
	if err != nil {
		stop()
		return nil, err
	}
	s := &stream{
		client: client,
		frames: make(chan result, frameBuffer),
		room:   semaphore.NewWeighted(frameBufferBytes),
		ended:  make(chan struct{}),
		quit:   make(chan struct{}),
		stop:   stop,
	}
	defer func() {
		if err != nil {
			stop()
			client.Close()
		}
	}()
	desc, _, err := client.Describe(u)
	if err != nil {
		return nil, c.failure(path, err)
	}
	media, forma, cdc, err := findVideo(desc)
	if err != nil {
		return nil, failure(err)
	}
	asm, err := newAssembler(cdc)
	if err != nil {
		return nil, err
	}
	if _, err = client.Setup(desc.BaseURL, media, 0, 0); err != nil {
		return nil, c.failure(path, err)
	}
	client.OnPacketRTP(media, forma, s.receive(runCtx, asm, clock))
	// A camera can send video before it answers the request to play. The client reads
	// both in order, so the task must read frames before the answer arrives.
	go func() {
		defer close(s.ended)
		_, err := client.Play(nil)
		if err == nil {
			err = client.Wait()
		}
		client.Close()
		if s.err == nil {
			s.err = c.failure(path, err)
		}
	}()
	return s, nil
}

// receive returns the callback that adds the packets of s to asm. The client calls it
// from one goroutine, which ends before the client does.
func (s *stream) receive(
	ctx context.Context,
	asm *assembler,
	clock *telem.MonoClock,
) func(*rtp.Packet) {
	return func(pkt *rtp.Packet) {
		if s.err != nil {
			return
		}
		res, err := asm.push(pkt)
		if err != nil {
			s.err = failure(err)
			s.stop()
			return
		}
		if res.sample == nil && res.skipped == "" {
			return
		}
		// A busy task holds the frame back below, so its time is taken here.
		if res.sample != nil {
			res.arrived = clock.Now()
		}
		// This fails only when the task closes the stream.
		if err := s.room.Acquire(ctx, int64(len(res.sample))); err != nil {
			return
		}
		select {
		case s.frames <- res:
		case <-s.quit:
		}
	}
}

// close ends the connection and waits for it.
func (s *stream) close() {
	s.once.Do(func() { close(s.quit) })
	s.stop()
	<-s.ended
}

// failure returns the driver.Failure for an error of the client of c, which names the
// host of c but no credentials.
func (c connection) failure(path string, err error) error {
	if _, ok := errors.AsType[driver.Failure](err); ok {
		return err
	}
	if status, ok := errors.AsType[liberrors.ErrClientBadStatusCode](err); ok {
		return c.refusal(path, status)
	}
	if auth, ok := errors.AsType[liberrors.ErrClientAuthSetup](err); ok {
		return driver.Failure{
			Message: "Camera refused the login",
			Description: fmt.Sprintf(
				"The camera asks for a login method that Synnax does not support: %s.",
				auth.Err,
			),
		}
	}
	return temporary(fmt.Sprintf(
		"The connection to the camera at %s failed: %s.", c.host, err,
	))
}

// refusal returns the driver.Failure for an answer of the camera other than OK. A
// camera locks out a client after a few refused logins, so a refused login is not
// temporary.
func (c connection) refusal(
	path string,
	status liberrors.ErrClientBadStatusCode,
) error {
	refused := status.Code == base.StatusUnauthorized ||
		status.Code == base.StatusForbidden
	if refused && c.user == nil {
		return driver.Failure{
			Message: "Camera needs a login",
			Description: "The camera needs a login. Set the user name and the " +
				"password on the camera device, " +
				"then start the task again.",
		}
	}
	if refused {
		return driver.Failure{
			Message: "Camera refused the login",
			Description: "The camera refused the user name or the password. Check " +
				"both on the camera device, then start the task again.",
		}
	}
	if status.Code == base.StatusNotFound {
		return temporary(fmt.Sprintf(
			"The camera at %s has no stream at %s. Check the path of the stream in "+
				"the manual or the web page of the camera.",
			c.host, path,
		))
	}
	return temporary(fmt.Sprintf(
		"The camera at %s answered with status %d (%s).",
		c.host, status.Code, status.Message,
	))
}

// temporary returns a driver.Failure that a task recovers from by trying again.
func temporary(description string) error {
	return errors.Mark(driver.Failure{
		Message: "Failed to read camera", Description: description,
	}, driver.ErrTemporary)
}

// failure returns the driver.Failure for a stream that a video channel cannot hold.
func failure(err error) error {
	switch {
	case errors.Is(err, errBFrames):
		return driver.Failure{
			Message: "Stream has B-frames",
			Description: "Live video cannot show B-frames, because each one waits for " +
				"a later frame. Turn off B-frames in the video settings of the " +
				"camera, or set the H.264 profile to Baseline, then start the task " +
				"again.",
		}
	case errors.Is(err, errNoVideo):
		return driver.Failure{
			Message: "Stream has no H.264 or H.265 video",
			Description: "The stream has no H.264 or H.265 video. Set its video " +
				"encoding to H.264 or H.265 in the settings of the camera, then " +
				"start the task again.",
		}
	default:
		return err
	}
}
