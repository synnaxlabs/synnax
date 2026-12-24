// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package macos

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// controlLabel names the control job. launchd lets only root start the Core, so each
// connection to the socket of the control job makes launchd run Answer as root.
const controlLabel = "com.synnaxlabs.core.control"

// controlJob is the job file of the control job. Mode 438 is 0666: every user can
// connect.
const controlJob = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
    "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>service</string>
        <string>control</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
        <key>HOME</key>
        <string>%s</string>
    </dict>
    <key>Sockets</key>
    <dict>
        <key>Control</key>
        <dict>
            <key>SockPathName</key>
            <string>%s</string>
            <key>SockPathMode</key>
            <integer>438</integer>
        </dict>
    </dict>
    <key>inetdCompatibility</key>
    <dict>
        <key>Wait</key>
        <false/>
    </dict>
    <key>StandardErrorPath</key>
    <string>/dev/null</string>
</dict>
</plist>
`

func (h Host) controlJob() string {
	return fmt.Sprintf(
		controlJob,
		controlLabel,
		escape(h.Binary()),
		escape(h.Dir()),
		escape(h.socket()),
	)
}

// socket returns the path of the socket of the control job.
func (h Host) socket() string {
	return filepath.Join(h.Root, "var", "run", controlLabel+".sock")
}

// updateControl makes the control job match this version of the Core, and loads it.
func (h Host) updateControl() error {
	// The job must not answer before macOS has the rule of the right.
	if err := h.writeRight(); err != nil {
		return err
	}
	changed, err := h.writeJob(controlLabel, h.controlJob())
	if err != nil {
		return err
	}
	loaded, err := h.loaded(controlLabel)
	if err != nil || (loaded && !changed) {
		return err
	}
	if loaded {
		if err = h.launchctl("bootout", target(controlLabel)); err != nil {
			return err
		}
	}
	return h.launchctl("bootstrap", domain, h.jobPath(controlLabel))
}

func (h Host) removeControl() error {
	loaded, err := h.loaded(controlLabel)
	if err != nil {
		return err
	}
	if loaded {
		if err = h.launchctl("bootout", target(controlLabel)); err != nil {
			return err
		}
	}
	for _, path := range []string{h.jobPath(controlLabel), h.socket()} {
		if err = os.Remove(path); errors.Skip(err, os.ErrNotExist) != nil {
			return err
		}
	}
	return h.removeRight()
}

const (
	verbStart     = "start"
	verbStartHeld = "start-held"
	verbStop      = "stop"
	verbRestart   = "restart"
	verbSet       = "set"
	verbLog       = "log"
	verbSupport   = "support-file"

	maxRequest     = 64
	requestTimeout = 5 * time.Second
	answerTimeout  = 30 * time.Second
)

// Actions are what Answer does for an administrator.
type Actions struct {
	// StartHeld ends a hold and starts the Core.
	StartHeld func() error
	// Stop stops the Core and holds it for the administrator with the given name.
	Stop func(administrator string) error
	// Restart restarts the Core.
	Restart func() error
	// Set changes a setting of the Core. It checks both values, which come from the
	// request.
	Set func(setting, value string) error
	// Log returns the recent log of the Core.
	Log func() ([]byte, error)
	// SupportFile returns the support file of the Core.
	SupportFile func() ([]byte, error)
}

var errUnknown = errors.New("the request is not known")

// Answer reads one request from conn, does it, and answers. It runs as root for any
// user of the computer, so it does only what a request names from a fixed list, and
// repeats nothing of the request.
//
// A request is one line. The line "start" starts the Core for any user, and fails under
// a hold. Each other line needs an administrator: "start-held", "stop", "restart",
// "set" with a setting and a value, "log", and "support-file". After such a line comes
// the external form of a macOS authorization, which must give the right controlRight.
// The answer to the last two holds the bytes of the file, so no request names a path.
func (h Host) Answer(conn net.Conn, actions Actions) error {
	if err := conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		return err
	}
	// The line can be shorter than what the user sent, which then fails as well.
	request := bufio.NewReader(io.LimitReader(conn, maxRequest+authorizationSize))
	line, err := request.ReadString('\n')
	if err != nil {
		return err
	}
	var data []byte
	action, administrator := h.parse(conn, line, actions)
	switch {
	case action == nil:
		err = errUnknown
	case administrator:
		authorization := make([]byte, authorizationSize)
		if _, err = io.ReadFull(request, authorization); err != nil {
			return err
		}
		if err = h.authorize(authorization); err == nil {
			data, err = action()
		}
	default:
		data, err = action()
	}
	timeout := requestTimeout
	if len(data) > 0 {
		timeout = answerTimeout
	}
	return errors.Combine(
		conn.SetDeadline(time.Now().Add(timeout)),
		answer.Write(conn, data, err),
	)
}

// change returns an action that does f and returns no data.
func change(f func() error) func() ([]byte, error) {
	return func() ([]byte, error) { return nil, f() }
}

// parse returns what the line of a request asks for, or nil for an unknown line. It
// also reports whether only an administrator may ask for it.
func (h Host) parse(
	conn net.Conn,
	line string,
	actions Actions,
) (action func() ([]byte, error), administrator bool) {
	words := strings.Split(strings.TrimSuffix(line, "\n"), " ")
	if len(words) == 3 && words[0] == verbSet {
		return change(func() error { return actions.Set(words[1], words[2]) }), true
	}
	if len(words) != 1 {
		return nil, false
	}
	switch words[0] {
	case verbStart:
		return change(h.startForUser), false
	case verbStartHeld:
		return change(actions.StartHeld), true
	case verbStop:
		return change(func() error {
			name, err := peerName(conn)
			if err != nil {
				return err
			}
			return actions.Stop(name)
		}), true
	case verbRestart:
		return change(actions.Restart), true
	case verbLog:
		return actions.Log, true
	case verbSupport:
		return actions.SupportFile, true
	default:
		return nil, false
	}
}

// peerName returns the name of the user at the other end of conn.
func peerName(conn net.Conn) (string, error) {
	local, ok := conn.(*net.UnixConn)
	if !ok {
		return "", errors.Newf("a %T has no user", conn)
	}
	raw, err := local.SyscallConn()
	if err != nil {
		return "", err
	}
	var (
		peer    *unix.Xucred
		peerErr error
	)
	if err = raw.Control(func(fd uintptr) {
		peer, peerErr = unix.GetsockoptXucred(
			int(fd),
			unix.SOL_LOCAL,
			unix.LOCAL_PEERCRED,
		)
	}); err != nil {
		return "", err
	}
	if peerErr != nil {
		return "", errors.Wrap(peerErr, "failed to read the user of the request")
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(peer.Uid), 10))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

func (h Host) startForUser() error {
	if err := launch.CheckHold(h.StateDir(), h); err != nil {
		return err
	}
	return h.Start()
}

// RequestStart asks the control job to start the Core, which any user may do.
func (h Host) RequestStart() (err error) {
	if installed, err := h.Installed(); err != nil {
		return err
	} else if !installed {
		return errNotInstalled
	}
	conn, err := net.DialTimeout("unix", h.socket(), requestTimeout)
	if err != nil {
		return errors.Wrap(err, "failed to ask macOS to start the Core")
	}
	defer func() { err = errors.Combine(err, conn.Close()) }()
	if err = conn.SetDeadline(time.Now().Add(answerTimeout)); err != nil {
		return err
	}
	if _, err = io.WriteString(conn, verbStart+"\n"); err != nil {
		return err
	}
	return answer.Read(conn)
}
