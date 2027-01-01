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
	"fmt"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// testConnectionArgs are the arguments of a test_connection command.
type testConnectionArgs struct {
	// Camera is the camera to test. It need not be stored yet, but its certificates
	// must be.
	Camera camera.Camera `json:"camera"`
}

// testConnection asks the camera of cmd for a stream, with the password and the client
// certificate that the grant of cmd holds. The path of a stream is on the task, so any
// answer but a refused login passes. It logs in at most once, because many cameras lock
// out a client after a few refused logins.
func (s scanner) testConnection(ctx context.Context, cmd task.Command) error {
	var args testConnectionArgs
	granted, err := s.cameras.secrets.UnmarshalArgs(
		ctx, s.rack.ResourceID(), cmd, &args,
	)
	if err != nil {
		return err
	}
	cam := args.Camera
	if err := validateConnection(cam); err != nil {
		return driver.SettingsFailure("camera", err)
	}
	var conn connection
	err = s.cameras.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if t, ok := cam.Transport.Variant.(xtls.TLSTransport); ok {
			if err := xtls.CheckGranted(
				ctx, snap, s.cameras.certs, t.TLS, granted,
			); err != nil {
				return err
			}
		}
		if conn, err = s.cameras.dial(ctx, snap, cam); err != nil {
			return err
		}
		conn.user, err = userOf(cam, granted.Lookup)
		return err
	})
	if errors.Is(err, validate.ErrValidation) || errors.Is(err, query.ErrNotFound) {
		return driver.SettingsFailure("camera", err)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	client, u, err := conn.open(ctx, "/", s.timeout)
	if err != nil {
		return err
	}
	defer client.Close()
	if _, _, err = client.Describe(u); err == nil || answered(err) {
		return nil
	}
	return conn.testFailure(ctx, err)
}

// validateConnection validates the fields of cam that a connection uses.
func validateConnection(cam camera.Camera) error {
	v := validate.New()
	v.Exec(func() error {
		return validate.PathedError(cam.Address.Validate(), "address")
	})
	v.Exec(func() error {
		return validate.PathedError(cam.Transport.Validate(), "transport")
	})
	v.Exec(func() error { return validate.PathedError(cam.Auth.Validate(), "auth") })
	return v.Error()
}

// answered reports whether err, the error of a request for a stream, comes from an
// answer of the camera that does not refuse the login.
func answered(err error) bool {
	if status, ok := errors.AsType[liberrors.ErrClientBadStatusCode](err); ok {
		return status.Code != base.StatusUnauthorized &&
			status.Code != base.StatusForbidden
	}
	if _, ok := errors.AsType[liberrors.ErrClientContentTypeMissing](err); ok {
		return true
	}
	if _, ok := errors.AsType[liberrors.ErrClientContentTypeUnsupported](err); ok {
		return true
	}
	if _, ok := errors.AsType[liberrors.ErrClientSDPInvalid](err); ok {
		return true
	}
	// The guard refuses to follow a redirect, which is an answer too.
	_, moved := errors.AsType[driver.Failure](err)
	return moved
}

// testFailure returns the failure for err, the error of a request to the camera of c
// under ctx that the camera refused or did not answer.
func (c connection) testFailure(ctx context.Context, err error) error {
	if _, ok := errors.AsType[liberrors.ErrClientBadStatusCode](err); ok {
		if c.user == nil {
			return driver.Failure{
				Message:     "Camera needs a login",
				Description: "Set the user name and the password of the camera.",
			}
		}
		return driver.Failure{
			Message: "Camera refused the login",
			Description: "The camera refused the user name or the password. Check " +
				"both. Some cameras lock a user out after a few wrong logins.",
		}
	}
	if _, ok := errors.AsType[liberrors.ErrClientAuthSetup](err); ok {
		return c.failure("/", err)
	}
	if f, ok := driver.CertificateFailure(err); ok {
		return f
	}
	reason := fmt.Sprintf("The connection to the camera at %s failed: %s.", c.host, err)
	// The timeouts of the client are as long as that of ctx, so either can end first.
	_, timedOut := errors.AsType[liberrors.ErrClientRequestTimedOut](err)
	if timedOut || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = fmt.Sprintf("The camera at %s did not answer.", c.host)
	}
	return driver.Failure{
		Message: "Failed to reach camera",
		Description: reason + " Check the host, the port, and the encryption, and that " +
			"the network of the Core can reach the camera.",
	}
}
