// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codesign

import (
	"context"
	"crypto/x509"
	"slices"
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// organization is the name of Synnax in its code signing certificates. The certificates
// last some days each, so only the name stays the same.
const organization = "Synnax Labs, Inc."

var (
	wintrust       = windows.NewLazySystemDLL("wintrust.dll")
	provData       = wintrust.NewProc("WTHelperProvDataFromStateData")
	signerFromData = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	certFromSigner = wintrust.NewProc("WTHelperGetProvCertFromChain")
)

func check(_ context.Context, path string) (err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	data := &windows.WinTrustData{
		Size:             uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:         windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE,
		UnionChoice:      windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&windows.WinTrustFileInfo{
			Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
			FilePath: name,
		}),
		StateAction: windows.WTD_STATEACTION_VERIFY,
		ProvFlags:   windows.WTD_REVOCATION_CHECK_NONE,
	}
	verify := func() error {
		return windows.WinVerifyTrustEx(
			windows.InvalidHWND,
			&windows.WINTRUST_ACTION_GENERIC_VERIFY_V2,
			data,
		)
	}
	err = verify()
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		err = errors.Combine(err, verify())
	}()
	if err != nil {
		return err
	}
	return checkSigner(data.StateData)
}

// providerSigner is the start of a CRYPT_PROVIDER_SGNR.
type providerSigner struct {
	_ uint32
	// verifyAsOf is the time of the signature, or now when the signature has none.
	verifyAsOf windows.Filetime
}

// providerCert is the start of a CRYPT_PROVIDER_CERT.
type providerCert struct {
	_    uint32
	cert *windows.CertContext
}

// find calls proc, and returns the address that it finds in the state of a signature.
func find(proc *windows.LazyProc, args ...uintptr) (uintptr, error) {
	at, _, err := proc.Call(args...)
	if at == 0 {
		return 0, errors.Wrap(err, "the signature names no signer")
	}
	return at, nil
}

// checkSigner checks the signer of a signature that verified with the given state.
func checkSigner(state windows.Handle) error {
	data, err := find(provData, uintptr(state))
	if err != nil {
		return err
	}
	at, err := find(signerFromData, data, 0, 0, 0)
	if err != nil {
		return err
	}
	signer := *(**providerSigner)(unsafe.Pointer(&at))
	if at, err = find(certFromSigner, at, 0); err != nil {
		return err
	}
	cert := *(**providerCert)(unsafe.Pointer(&at))
	if cert.cert == nil {
		return errors.New("the signature has no certificate")
	}
	parsed, err := x509.ParseCertificate(
		unsafe.Slice(cert.cert.EncodedCert, cert.cert.Length),
	)
	if err != nil {
		return errors.Wrap(err, "failed to read the certificate of the signer")
	}
	if !slices.Equal(parsed.Subject.Organization, []string{organization}) {
		return errors.Newf("%s signed it, and not %s", parsed.Subject, organization)
	}
	return checkChain(cert.cert, &signer.verifyAsOf)
}

const (
	// localMachine is HCCE_LOCAL_MACHINE.
	localMachine = windows.Handle(1)
	codeSigning  = "1.3.6.1.5.5.7.3.3"
)

// checkChain checks that the computer trusts cert to sign code at the time at. The
// check of the signature also trusts the root certificates that only the current user
// added, and a program can add one without the rights of an administrator.
func checkChain(cert *windows.CertContext, at *windows.Filetime) error {
	usage, err := windows.BytePtrFromString(codeSigning)
	if err != nil {
		return err
	}
	var chain *windows.CertChainContext
	if err = windows.CertGetCertificateChain(
		localMachine,
		cert,
		at,
		cert.Store,
		&windows.CertChainPara{
			Size: uint32(unsafe.Sizeof(windows.CertChainPara{})),
			RequestedUsage: windows.CertUsageMatch{
				Type: windows.USAGE_MATCH_TYPE_AND,
				Usage: windows.CertEnhKeyUsage{
					Length:           1,
					UsageIdentifiers: &usage,
				},
			},
		},
		0,
		0,
		&chain,
	); err != nil {
		return errors.Wrap(err, "failed to check the certificate of the signer")
	}
	defer windows.CertFreeCertificateChain(chain)
	if status := chain.TrustStatus.ErrorStatus; status != 0 {
		return errors.Newf(
			"this computer does not trust the certificate of the signer (0x%x)",
			status,
		)
	}
	return nil
}
