// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"crypto/tls"
	"slices"
	"sync"
)

// RecordCurves makes cfg, the config of a TLS server, accept only TLS 1.3, and returns
// a function that lists the key exchange group of each handshake so far. The server
// records a group after it sends its last handshake message, so a client that then
// rejects the certificate of the server still has its group recorded. RecordCurves
// keeps a VerifyConnection that cfg already has, and calls it after it records.
func RecordCurves(cfg *tls.Config) func() []tls.CurveID {
	var (
		mu     sync.Mutex
		curves []tls.CurveID
	)
	cfg.MinVersion = tls.VersionTLS13
	verify := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		mu.Lock()
		curves = append(curves, cs.CurveID)
		mu.Unlock()
		if verify == nil {
			return nil
		}
		return verify(cs)
	}
	return func() []tls.CurveID {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(curves)
	}
}
