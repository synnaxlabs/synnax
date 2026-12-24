// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setting changes the settings of the Core that a user can change without an
// editor, in the config file of the service.
package setting

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/validate"
	"go.yaml.in/yaml/v3"
)

// portName is the name of the setting that holds the port of the Core.
const portName = "port"

// Change is a new value for one setting.
type Change struct{ port uint16 }

// Parse returns the change of the setting name to value. It returns an error that wraps
// validate.ErrValidation for another name, and for a value that the setting cannot
// have. The error does not repeat the name or the value.
func Parse(name, value string) (Change, error) {
	if name != portName {
		return Change{}, errors.Mark(
			errors.New("the setting is not known. The one setting is "+portName),
			validate.ErrValidation,
		)
	}
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil || port == 0 {
		return Change{}, errors.Mark(
			errors.New("a port is a number from 1 to 65535"),
			validate.ErrValidation,
		)
	}
	return Change{port: uint16(port)}, nil
}

// Config is how a Change reaches the Core.
type Config struct {
	// Path is the path of the config file.
	//
	// [REQUIRED]
	Path string
	// Save replaces the config file with data.
	//
	// [REQUIRED]
	Save func(data []byte) error
	// Restart restarts the Core, and returns nil once it serves.
	//
	// [REQUIRED]
	Restart func() error
}

// Apply saves the change and restarts the Core with it. It changes nothing when the
// Core cannot use the new value. When the Core does not start with the new value, Apply
// puts the old file back, restarts the Core with that, and returns an error.
func (c Change) Apply(ctx context.Context, cfg Config) error {
	old, err := os.ReadFile(filepath.Clean(cfg.Path))
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err = yaml.Unmarshal(old, &doc); err != nil {
		return errors.Wrapf(err, "failed to read %s", cfg.Path)
	}
	l, err := findListener(&doc)
	if err != nil {
		return errors.Wrapf(err, "failed to change the port in %s", cfg.Path)
	}
	before := *l.Address.Port
	if before == c.port {
		return errors.Mark(
			errors.Newf("the Core has port %d already", before),
			validate.ErrValidation,
		)
	}
	l.Address.Port = &c.port
	if err = l.CheckPort(ctx); err != nil {
		return err
	}
	l.address.Value = net.HostPort(l.Address, 0)
	data, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	if err = cfg.Save(data); err != nil {
		return errors.Wrapf(err, "failed to save port %d", c.port)
	}
	if err = cfg.Restart(); err == nil {
		return nil
	}
	err = errors.Wrapf(err, "the restart with port %d failed", c.port)
	if saveErr := cfg.Save(old); saveErr != nil {
		return errors.Wrapf(
			err,
			"failed to put port %d back in %s: %s. Before that",
			before,
			cfg.Path,
			saveErr.Error(),
		)
	}
	if backErr := cfg.Restart(); backErr != nil {
		return errors.Wrapf(
			err,
			"port %d is back, but the Core does not start with it: %s. Before that",
			before,
			backErr.Error(),
		)
	}
	return errors.Wrapf(err, "the Core has port %d again", before)
}

// listenerNode is the listener in a config file, with the node that holds its address.
type listenerNode struct {
	server.Listener
	address *yaml.Node
}

// findListener returns the one listener in the config file doc.
func findListener(doc *yaml.Node) (listenerNode, error) {
	var l listenerNode
	if len(doc.Content) == 0 {
		return l, errors.New("the file is empty")
	}
	l.address = find(doc.Content[0], listener.FlagListen)
	if l.address != nil && l.address.Kind == yaml.SequenceNode {
		if len(l.address.Content) != 1 {
			return l, errors.Newf(
				"the file has %d listeners. Change their ports in the file",
				len(l.address.Content),
			)
		}
		item := l.address.Content[0]
		if loopback := find(item, "loopback"); loopback != nil {
			if err := loopback.Decode(&l.Loopback); err != nil {
				return l, err
			}
		}
		l.address = find(item, "address")
	}
	if l.address == nil || l.address.Kind != yaml.ScalarNode {
		return l, errors.New("the file has no listen address")
	}
	var err error
	if l.Address, err = net.Parse(l.address.Value); err != nil {
		return l, err
	}
	if l.Address.Port == nil {
		return l, errors.New("the listen address in the file has no port")
	}
	return l, nil
}

// find returns the value of key in the mapping node, or nil when there is none. The
// Core ignores the case of a key as well.
func find(node *yaml.Node, key string) *yaml.Node {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if strings.EqualFold(node.Content[i].Value, key) {
			return node.Content[i+1]
		}
	}
	return nil
}
