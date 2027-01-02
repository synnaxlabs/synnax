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
	"bytes"
	"context"
	"os/exec"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// controlRight is the macOS authorization right that lets a person stop the Core and
// change it. The program that sends a request to the control job gets it from macOS,
// which asks the person for Touch ID or a password.
const controlRight = "com.synnaxlabs.core.manage"

// authorizationSize is the size of the external form of an authorization
// (kAuthorizationExternalFormLength).
const authorizationSize = 32

// controlRule is the rule of controlRight. Only a member of the admin group gets the
// right, and macOS asks again for each authorization. The control job must check an
// authorization within the timeout, in seconds.
const controlRule = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
    "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>class</key>
    <string>user</string>
    <key>group</key>
    <string>admin</string>
    <key>allow-root</key>
    <false/>
    <key>shared</key>
    <false/>
    <key>timeout</key>
    <integer>30</integer>
    <key>comment</key>
    <string>Stop, start, and change the Synnax Core.</string>
    <key>default-prompt</key>
    <dict>
        <key>en</key>
        <string>Synnax Core Manager wants to make a change.</string>
    </dict>
</dict>
</plist>
`

var errNotAuthorized = errors.New("only an administrator can do this")

// authorize returns nil when the authorization in its external form gives controlRight.
func (h Host) authorize(ctx context.Context, authorization []byte) error {
	// The program waits without end for the rest of an authorization that is too short.
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.Security, "-q", "authorize", "-i", controlRight)
	cmd.Stdin = bytes.NewReader(authorization)
	err := cmd.Run()
	if _, refused := errors.AsType[*exec.ExitError](err); refused {
		return errNotAuthorized
	}
	return err
}

// writeRight gives macOS the rule of controlRight. It replaces a rule that exists,
// because macOS lets every user add a right that does not.
func (h Host) writeRight() error {
	return h.changeRight(controlRule, "write")
}

// removeRight removes controlRight, if macOS has it.
func (h Host) removeRight() error {
	err := exec.Command(h.Security, "authorizationdb", "read", controlRight).Run()
	if _, missing := errors.AsType[*exec.ExitError](err); missing {
		return nil
	}
	if err != nil {
		return err
	}
	return h.changeRight("", "remove")
}

func (h Host) changeRight(rule, action string) error {
	cmd := exec.Command(h.Security, "authorizationdb", action, controlRight)
	cmd.Stdin = strings.NewReader(rule)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to %s the right %s: %s",
			action,
			controlRight,
			strings.TrimSpace(string(out)),
		)
	}
	return nil
}
