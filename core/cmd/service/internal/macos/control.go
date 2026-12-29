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
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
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
	verbUpdate    = "update"
	verbWhenIdle  = "update-when-idle"

	// Only the Core sends these verbs. The last three are for a client of the Core.
	verbResume       = "update-resume-when-idle"
	verbCoreUpdate   = "core-update"
	verbCoreWhenIdle = "core-update-when-idle"
	verbCoreResume   = "core-update-resume"

	// maxRequest is the most bytes that a line can have, with its end. The longest one
	// sets every setting.
	maxRequest     = 256
	requestTimeout = 5 * time.Second
	answerTimeout  = 30 * time.Second
)

// Actions are what Answer does with the service.
type Actions struct {
	// Restart restarts the Core for any user. It fails under a hold.
	Restart func() error
	// StartHeld ends a hold and starts the Core.
	StartHeld func() error
	// Stop stops the Core and holds it for the administrator with the given name.
	Stop func(administrator string) error
	// Set changes settings of the Core. It checks the words, which come from the
	// request and hold the name of each setting before its value.
	Set func(settings []string) error
}

// handedOver holds the arguments of the `synnax` command for each verb that another
// process does and that has no value.
var handedOver = map[string][]string{
	"update-file":           {"update", "--file", "-"},
	"update-file-when-idle": {"update", "--file", "-", "--when-idle"},
	"update-resume":         {"update", "resume"},
	"update-cancel":         {"update", "cancel"},
	"update-retry":          {"update", "retry"},
	"undo":                  {"update", "undo", "--yes"},
	"setup":                 {"service", "setup"},
	"keep-password":         {"service", "keep-password"},
	"move":                  {"service", "move"},
	"move-cancel":           {"service", "move", "--cancel"},
	"use-data":              {"service", "use-data"},
	"uninstall":             {"service", "uninstall"},
}

var errUnknown = errors.New("the request is not known")

// request is what a user of the computer asks for.
type request struct {
	// do returns the bytes for the answer, which are empty for a change.
	do func() ([]byte, error)
	// administrator is whether an authorization must come after the line.
	administrator bool
	// handsOver is whether do gives the connection to another process, which answers.
	handsOver bool
}

// change returns the work of a request that does f and gives no data.
func change(f func() error) func() ([]byte, error) {
	return func() ([]byte, error) { return nil, f() }
}

// Answer reads one request from conn, does it, and answers. It runs as root for any
// user of the computer, so it does only what a request names from a fixed list, and
// repeats nothing of the request.
//
// A request is one line. The lines "start" and "restart" start the Core for any user,
// and fail under a hold. Four lines work only for root, which is the Core:
// "update-resume-when-idle", "core-update" or "core-update-when-idle" with a version,
// and "core-update-resume". Each other line needs an administrator: "start-held",
// "stop", "set" with settings and their values, "update" or "update-when-idle" with a
// version, "update-file", "update-file-when-idle", "update-resume", "update-cancel",
// "update-retry", "undo", "setup", "keep-password", "move", "move-cancel", "use-data",
// and "uninstall". After such a line comes the external form of a macOS authorization,
// which must give the right controlRight. After that comes the content of the file, the
// new password for "setup", or the path of the new data folder for "move", as
// answer.NewFile reads it. For "use-data" comes the stream of storage.Source.Send.
//
// The answer to a line that starts with "core" holds the ID of the process that updates
// the Core. For each request of an administrator from "update" on, another process
// reads the rest and answers.
func (h Host) Answer(conn net.Conn, actions Actions) error {
	if err := conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		return err
	}
	line, err := readLine(conn)
	if err != nil {
		return err
	}
	var data []byte
	req, known := h.parse(conn, line, actions)
	if !known {
		err = errUnknown
	}
	if req.administrator {
		authorization := make([]byte, authorizationSize)
		if _, err = io.ReadFull(conn, authorization); err != nil {
			return err
		}
		err = h.authorize(authorization)
	}
	if err == nil {
		if data, err = req.do(); err == nil && req.handsOver {
			return nil
		}
	}
	return errors.Combine(
		conn.SetDeadline(time.Now().Add(requestTimeout)),
		answer.Write(conn, data, err),
	)
}

// readLine reads one line, and nothing after it, because the rest can be for another
// process.
func readLine(r io.Reader) (string, error) {
	line := make([]byte, 0, maxRequest)
	for b := make([]byte, 1); len(line) < maxRequest; line = append(line, b[0]) {
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		if b[0] == '\n' {
			return string(line), nil
		}
	}
	return "", errors.New("the request is too long")
}

// parse returns what the line of a request asks for, or false for an unknown line.
func (h Host) parse(conn net.Conn, line string, actions Actions) (request, bool) {
	words := strings.Split(line, " ")
	verb, args := words[0], words[1:]
	if verb == verbSet && len(args) > 0 && len(args)%2 == 0 {
		return request{
			do:            change(func() error { return actions.Set(args) }),
			administrator: true,
		}, true
	}
	if len(args) == 1 {
		return h.parseUpdate(conn, verb, args[0])
	}
	if len(args) != 0 {
		return request{}, false
	}
	if args, ok := handedOver[verb]; ok {
		return h.handOver(conn, args), true
	}
	switch verb {
	case verbStart:
		return request{do: change(h.startForUser)}, true
	case verbStartHeld:
		return request{do: change(actions.StartHeld), administrator: true}, true
	case verbStop:
		return request{do: change(func() error {
			name, err := peerName(conn)
			if err != nil {
				return err
			}
			return actions.Stop(name)
		}), administrator: true}, true
	case verbRestart:
		return request{do: change(actions.Restart)}, true
	case verbResume:
		return request{do: change(func() error {
			_, err := h.startForCore(conn, launch.ResumeArgs(true))
			return err
		})}, true
	case verbCoreResume:
		return request{do: func() ([]byte, error) {
			return h.startForCore(conn, launch.ResumeArgs(false))
		}}, true
	default:
		return request{}, false
	}
}

// parseUpdate returns what verb asks for with Core version to, or false for another
// verb and for a version that is not valid.
func (h Host) parseUpdate(conn net.Conn, verb, to string) (request, bool) {
	if !version.Valid(to) {
		return request{}, false
	}
	switch verb {
	case verbUpdate:
		return h.handOver(conn, []string{"update", to}), true
	case verbWhenIdle:
		return h.handOver(conn, []string{"update", to, "--when-idle"}), true
	case verbCoreUpdate, verbCoreWhenIdle:
		args, err := launch.UpdateArgs(to, verb == verbCoreWhenIdle)
		return request{do: func() ([]byte, error) {
			return h.startForCore(conn, args)
		}}, err == nil
	default:
		return request{}, false
	}
}

// handOver returns the request that an administrator makes for `synnax` with args.
func (h Host) handOver(conn net.Conn, args []string) request {
	return request{
		do: change(func() error {
			_, err := h.startProcess(conn, args)
			return err
		}),
		administrator: true,
		handsOver:     true,
	}
}

// startForCore starts `synnax` with args when the Core is at the other end of conn, and
// returns the ID of the process as text.
func (h Host) startForCore(conn net.Conn, args []string) ([]byte, error) {
	id, err := peerID(conn)
	if err != nil {
		return nil, err
	}
	if id != 0 {
		return nil, errors.New("only the Core can ask for this")
	}
	process, err := h.startProcess(nil, args)
	if err != nil {
		return nil, err
	}
	return []byte(strconv.Itoa(process)), nil
}

// startProcess starts `synnax` with args in a process of its own, because an update and
// an uninstall replace or remove this job. It returns the ID of that process. When conn
// is not nil, that process reads the rest of conn and answers.
func (h Host) startProcess(conn net.Conn, args []string) (process int, err error) {
	cmd := exec.Command(h.Binary(), args...)
	if conn != nil {
		local, ok := conn.(*net.UnixConn)
		if !ok {
			return 0, errors.Newf("a %T cannot go to another process", conn)
		}
		f, err := local.File()
		if err != nil {
			return 0, err
		}
		defer func() { err = errors.Combine(err, f.Close()) }()
		cmd.Args = append(cmd.Args, "--answer", answer.StdinID)
		cmd.Stdin = f
	}
	// launchd ends the process group of a job with the job.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return 0, errors.Wrapf(err, "failed to start synnax %s", args[0])
	}
	return cmd.Process.Pid, nil
}

// Detach starts `synnax` with args in a process of its own, which goes on after this
// process ends and after the person logs out.
func (h Host) Detach(args ...string) error {
	_, err := h.startProcess(nil, args)
	return err
}

// peerName returns the name of the user at the other end of conn.
func peerName(conn net.Conn) (string, error) {
	id, err := peerID(conn)
	if err != nil {
		return "", err
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(id), 10))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// peerID returns the ID of the user at the other end of conn.
func peerID(conn net.Conn) (uint32, error) {
	local, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.Newf("a %T has no user", conn)
	}
	raw, err := local.SyscallConn()
	if err != nil {
		return 0, err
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
		return 0, err
	}
	if peerErr != nil {
		return 0, errors.Wrap(peerErr, "failed to read the user of the request")
	}
	return peer.Uid, nil
}

func (h Host) startForUser() error {
	if err := launch.CheckHold(h.StateDir(), h); err != nil {
		return err
	}
	if err := installation.CheckSwitch(h.StateDir()); err != nil {
		return err
	}
	return h.Start()
}

// RequestStart asks the control job to start the Core, which any user may do.
func (h Host) RequestStart() error {
	return h.request(verbStart, "the Core", answerTimeout, answer.Read)
}

// RequestRestart asks the control job to restart the Core, which any user may do. It
// returns once the Core serves again. The start has no time limit, because the first
// start of a new version updates the data.
func (h Host) RequestRestart() error {
	return h.request(verbRestart, "the Core", 0, answer.Read)
}

// RequestResume asks the control job to install the update that waits, unless something
// records, which only root may do. It returns once the update starts, and the update
// then stops the Core.
func (h Host) RequestResume() error {
	return h.request(verbResume, "the update", answerTimeout, answer.Read)
}

// RequestUpdate asks the control job to update the Core to version to for a client of
// the Core, which only root may do. With whenIdle, the update waits until nothing
// records. It returns the ID of the process that updates the Core.
func (h Host) RequestUpdate(to string, whenIdle bool) (uint32, error) {
	verb := verbCoreUpdate
	if whenIdle {
		verb = verbCoreWhenIdle
	}
	return h.requestProcess(verb + " " + to)
}

// RequestResumeNow is RequestResume for a client of the Core. The update starts also
// when something records. It returns the ID of the process that updates the Core.
func (h Host) RequestResumeNow() (uint32, error) {
	return h.requestProcess(verbCoreResume)
}

// requestProcess asks the control job for line, and returns the ID of the process that
// it starts.
func (h Host) requestProcess(line string) (process uint32, err error) {
	read := func(r io.Reader) (err error) {
		process, err = answer.ReadID(r)
		return err
	}
	err = h.request(line, "the update", answerTimeout, read)
	return process, err
}

// request asks the control job for line, which starts what subject names, and gives the
// answer to read. The answer must come within limit, unless limit is 0.
func (h Host) request(
	line, subject string,
	limit time.Duration,
	read func(io.Reader) error,
) (err error) {
	if installed, err := h.Installed(); err != nil {
		return err
	} else if !installed {
		return errNotInstalled
	}
	conn, err := net.DialTimeout("unix", h.socket(), requestTimeout)
	if err != nil {
		return errors.Wrapf(err, "failed to ask macOS to start %s", subject)
	}
	defer func() { err = errors.Combine(err, conn.Close()) }()
	var deadline time.Time
	if limit > 0 {
		deadline = time.Now().Add(limit)
	}
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err = io.WriteString(conn, line+"\n"); err != nil {
		return err
	}
	return read(conn)
}
