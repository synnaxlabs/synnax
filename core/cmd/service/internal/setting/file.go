// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setting

import (
	"context"
	"strconv"
	"strings"

	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	certfile "github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"go.yaml.in/yaml/v3"
)

// The keys of a listener in a listen list.
const (
	keyAddress       = "address"
	keyLoopback      = "loopback"
	keyPlainLoopback = "plain-loopback"
	keyCert          = "cert"
	keySource        = "source"
)

// Encrypt returns the config data of a new Core, changed so that the Core serves TLS
// with a certificate that it makes, and only to programs on this computer, which may
// also connect without TLS. It returns validate.ErrValidation when data has another
// choice of certificate or a host that is not this computer.
func Encrypt(data []byte) ([]byte, error) {
	f, err := parse(data)
	if err != nil {
		return nil, err
	}
	if err = f.encrypt(); err != nil {
		return nil, err
	}
	if err = f.restrict(); err != nil {
		return nil, err
	}
	return f.bytes()
}

func setPort(port uint16) func(context.Context, *file) (string, error) {
	return func(ctx context.Context, f *file) (string, error) {
		l, err := f.listener()
		if err != nil {
			return "", err
		}
		before := *l.Address.Port
		if before == port {
			return format(before), nil
		}
		l.Address.Port = &port
		if err = l.CheckPort(ctx); err != nil {
			return "", err
		}
		l.address.Value = net.HostPort(l.Address, 0)
		return format(before), nil
	}
}

func format(port uint16) string { return strconv.Itoa(int(port)) }

func setEncryption(isOn bool) func(context.Context, *file) (string, error) {
	return func(_ context.Context, f *file) (string, error) {
		if _, err := f.listener(); err != nil {
			return "", err
		}
		insecure, err := isSet(f.root(), start.FlagInsecure)
		if err != nil || insecure != isOn {
			return switchValue(!insecure), err
		}
		if !isOn {
			set(f.root(), start.FlagInsecure, true)
			return on, nil
		}
		return off, f.encrypt()
	}
}

func setOtherComputers(isOn bool) func(context.Context, *file) (string, error) {
	return func(_ context.Context, f *file) (string, error) {
		l, err := f.listener()
		if err != nil || l.Loopback != isOn {
			return switchValue(!l.Loopback), err
		}
		if !isOn {
			return on, f.restrict()
		}
		remove(l.item, keyLoopback)
		return off, nil
	}
}

func setConsoleUpdates(isOn bool) func(context.Context, *file) (string, error) {
	return func(_ context.Context, f *file) (string, error) {
		// The Core counts a value that is not a boolean as off, also one that YAML
		// converts to a boolean, such as yes.
		value := find(f.root(), consoleUpdatesName)
		wasOn := value != nil && value.ShortTag() == "!!bool" &&
			strings.EqualFold(value.Value, "true")
		if wasOn != isOn {
			set(f.root(), consoleUpdatesName, isOn)
		}
		return switchValue(wasOn), nil
	}
}

// file is the config file of a Core, which keeps its comments and its order.
type file struct{ doc yaml.Node }

func parse(data []byte) (*file, error) {
	f := &file{}
	if err := yaml.Unmarshal(data, &f.doc); err != nil {
		return nil, err
	}
	if len(f.doc.Content) == 0 {
		return nil, errors.New("the file is empty")
	}
	return f, nil
}

func (f *file) root() *yaml.Node { return f.doc.Content[0] }

// bytes returns the content of the file. It returns the error of the Core when the Core
// cannot use the listeners in it.
func (f *file) bytes() ([]byte, error) {
	data, err := yaml.Marshal(&f.doc)
	if err != nil {
		return nil, err
	}
	v, err := readConfig(data)
	if err != nil {
		return nil, err
	}
	listeners, err := listener.Parse(v)
	if err != nil {
		return nil, err
	}
	if err = listeners.Validate(); err != nil {
		return nil, err
	}
	return data, nil
}

// listenerNode is the listener in a config file, with its nodes.
type listenerNode struct {
	server.Listener
	// address holds the address.
	address *yaml.Node
	// item is the entry of a listen list. It is nil when the file has only an address.
	item *yaml.Node
}

// listener returns the one listener in the file.
func (f *file) listener() (l listenerNode, err error) {
	l.address = find(f.root(), listener.FlagListen)
	if l.address != nil && l.address.Kind == yaml.SequenceNode {
		if len(l.address.Content) != 1 {
			return listenerNode{}, errors.Newf(
				"the file has %d listeners. Change them in the file",
				len(l.address.Content),
			)
		}
		l.item = l.address.Content[0]
		if l.Loopback, err = isSet(l.item, keyLoopback); err != nil {
			return listenerNode{}, err
		}
		l.address = find(l.item, keyAddress)
	}
	if l.address == nil || l.address.Kind != yaml.ScalarNode {
		return listenerNode{}, errors.New("the file has no listen address")
	}
	if l.Address, err = net.Parse(l.address.Value); err != nil {
		return listenerNode{}, err
	}
	if l.Address.Port == nil {
		return listenerNode{}, errors.New("the listen address in the file has no port")
	}
	return l, nil
}

// encrypt makes the Core serve TLS with a certificate that it makes, and also without
// TLS to programs on this computer. A listener that has a certificate keeps it.
func (f *file) encrypt() error {
	item, err := f.listenItem(auto.SourceType)
	if err != nil {
		return err
	}
	if find(item, keyCert) == nil {
		setCertSource(item, auto.SourceType)
	}
	if find(item, keyPlainLoopback) == nil {
		set(item, keyPlainLoopback, true)
	}
	set(f.root(), start.FlagInsecure, false)
	return nil
}

// restrict lets only programs on this computer connect.
func (f *file) restrict() error {
	makes, err := isSet(f.root(), cmdcert.FlagAutoCert)
	if err != nil {
		return err
	}
	insecure, err := isSet(f.root(), start.FlagInsecure)
	if err != nil {
		return err
	}
	// A Core with a certificate from `synnax cert node` keeps that one.
	source := certfile.SourceType
	if makes || insecure {
		source = auto.SourceType
	}
	item, err := f.listenItem(source)
	if err != nil {
		return err
	}
	set(item, keyLoopback, true)
	return nil
}

// listenItem returns the entry of the listener in the listen list. When the file has
// only an address, listenItem makes a list of it, with a certificate from source.
func (f *file) listenItem(source string) (*yaml.Node, error) {
	l, err := f.listener()
	if err != nil {
		return nil, err
	}
	if l.item != nil {
		return l.item, nil
	}
	address := *l.address
	item := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		text(keyAddress), &address,
	}}
	setCertSource(item, source)
	*l.address = yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{item}}
	// The Core refuses the setting beside a list, whose source does the same.
	if find(f.root(), cmdcert.FlagAutoCert) != nil {
		set(f.root(), cmdcert.FlagAutoCert, false)
	}
	return item, nil
}

// isSet returns the boolean key in the mapping node, or false when there is none.
func isSet(node *yaml.Node, key string) (is bool, err error) {
	if value := find(node, key); value != nil {
		err = value.Decode(&is)
	}
	return is, err
}

func setCertSource(item *yaml.Node, source string) {
	item.Content = append(item.Content, text(keyCert), &yaml.Node{
		Kind:    yaml.MappingNode,
		Content: []*yaml.Node{text(keySource), text(source)},
	})
}

func text(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: value}
}

// set sets the boolean key in the mapping node.
func set(node *yaml.Node, key string, value bool) {
	if old := find(node, key); old != nil {
		old.SetString(strconv.FormatBool(value))
		old.Tag, old.Style = "!!bool", 0
		return
	}
	node.Content = append(node.Content, text(key), text(strconv.FormatBool(value)))
}

// remove removes key from the mapping node.
func remove(node *yaml.Node, key string) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if strings.EqualFold(node.Content[i].Value, key) {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)
			return
		}
	}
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
