// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
)

const gateTimeout = 30 * time.Second

var domainDataFile = regexp.MustCompile(`^\d+\.domain$`)

// fileGate holds opens of domain data files while it is armed.
type fileGate struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	open    func()
}

func newFileGate() *fileGate {
	g := &fileGate{entered: make(chan struct{}, 1), release: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.release) })
	return g
}

// gates holds a fileGate for each channel directory.
type gates struct {
	byDir map[string]*fileGate
	sync.Mutex
}

func (g *gates) get(dir string) *fileGate {
	g.Lock()
	defer g.Unlock()
	gate, ok := g.byDir[dir]
	if !ok {
		gate = newFileGate()
		g.byDir[dir] = gate
	}
	return gate
}

// gatedFS gives each channel directory its own fileGate.
type gatedFS struct {
	fs.FS
	gate  *fileGate
	gates *gates
}

func newGatedFS(base fs.FS) *gatedFS {
	return &gatedFS{FS: base, gates: &gates{byDir: make(map[string]*fileGate)}}
}

func (g *gatedFS) gateFor(key cesium.ChannelKey) *fileGate {
	return g.gates.get(strconv.Itoa(int(key)))
}

func (g *gatedFS) Sub(name string) (fs.FS, error) {
	sub, err := g.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &gatedFS{FS: sub, gate: g.gates.get(name), gates: g.gates}, nil
}

func (g *gatedFS) park(name string) error {
	if g.gate == nil || !g.gate.armed.Load() || !domainDataFile.MatchString(name) {
		return nil
	}
	select {
	case g.gate.entered <- struct{}{}:
	default:
	}
	select {
	case <-g.gate.release:
		return nil
	case <-time.After(gateTimeout):
		return errors.New("file gate was not released")
	}
}

func (g *gatedFS) Open(name string, flag int) (fs.File, error) {
	if err := g.park(name); err != nil {
		return nil, err
	}
	return g.FS.Open(name, flag)
}

func (g *gatedFS) Stat(name string) (fs.FileInfo, error) {
	if err := g.park(name); err != nil {
		return nil, err
	}
	return g.FS.Stat(name)
}
