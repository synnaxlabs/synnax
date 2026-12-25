// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm

import (
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// grantStart lets each user who is logged in to this computer start the service, and
// gives them no other right. It changes nothing when they have the right already, or
// when an administrator denied them a right of the service.
func (s Service) grantStart() error {
	const access = windows.READ_CONTROL | windows.WRITE_DAC
	return s.open(access, func(service *mgr.Service) error {
		err := grantStart(service.Handle)
		return errors.Wrap(err, "failed to let users start the service")
	})
}

func grantStart(service windows.Handle) error {
	users, err := windows.CreateWellKnownSid(windows.WinInteractiveSid)
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(
		service,
		windows.SE_SERVICE,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if !(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(users) {
			continue
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE ||
			ace.Mask&windows.SERVICE_START != 0 {
			return nil
		}
	}
	dacl, err = windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.SERVICE_START,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(users),
		},
	}}, dacl)
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(
		service,
		windows.SE_SERVICE,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}
