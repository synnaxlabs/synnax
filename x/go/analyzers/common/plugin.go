// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package common holds the code that the analyzer plugins share.
package common

import (
	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

// Register registers a golangci-lint module plugin named name that runs analyzer with
// the load mode loadMode, one of the register.LoadMode constants.
func Register(name, loadMode string, analyzer *analysis.Analyzer) {
	register.Plugin(name, func(any) (register.LinterPlugin, error) {
		return plugin{analyzer: analyzer, loadMode: loadMode}, nil
	})
}

type plugin struct {
	analyzer *analysis.Analyzer
	loadMode string
}

func (p plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{p.analyzer}, nil
}

func (p plugin) GetLoadMode() string { return p.loadMode }
