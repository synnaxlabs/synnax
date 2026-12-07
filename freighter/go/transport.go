// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package freighter defines a protocol-agnostic transport for unary and streaming
// requests between Synnax services and clients. Transport packages such as grpc and
// http implement it.
package freighter

import "github.com/synnaxlabs/alamos"

// Payload represents a piece of data that can be sent over Freighter.
type Payload = any

type Transport interface {
	alamos.ReportProvider
	Use(middleware ...Middleware)
}

type Reporter struct {
	Protocol  string
	Encodings []string
}

func (t Reporter) Report() alamos.Report {
	rep := make(alamos.Report)
	rep["protocol"] = t.Protocol
	rep["encodings"] = t.Encodings
	return rep
}
