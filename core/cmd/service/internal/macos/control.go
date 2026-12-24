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
	"path/filepath"
	"strings"
	"time"

	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/x/errors"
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
	return nil
}

const (
	verbStart      = "start"
	answerOK       = "ok"
	maxRequest     = 64
	maxAnswer      = 4096
	requestTimeout = 5 * time.Second
	answerTimeout  = 30 * time.Second
)

// Answer reads one request from conn, does it, and answers. It runs as root for any
// user of the computer, so it does only what a request names from a fixed list, takes
// no argument, and repeats nothing of the request. The one request is a start, which it
// refuses under a hold.
func (h Host) Answer(conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		return err
	}
	// The line can be shorter than what the user sent, which then fails as well.
	line, err := bufio.NewReader(io.LimitReader(conn, maxRequest)).ReadString('\n')
	if err != nil {
		return err
	}
	answer := answerOK
	if line != verbStart+"\n" {
		answer = "the request is not known"
	} else if err = h.startForUser(); err != nil {
		answer = strings.ReplaceAll(err.Error(), "\n", " ")
	}
	if err = conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		return err
	}
	_, err = io.WriteString(conn, answer+"\n")
	return err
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
	answer, err := bufio.NewReader(io.LimitReader(conn, maxAnswer)).ReadString('\n')
	if err != nil {
		return errors.Wrap(err, "the control job of the Core gave no answer")
	}
	if answer = strings.TrimSuffix(answer, "\n"); answer != answerOK {
		return errors.New(answer)
	}
	return nil
}
