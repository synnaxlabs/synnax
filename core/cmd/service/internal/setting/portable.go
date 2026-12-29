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
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/viper"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/net"
	"go.yaml.in/yaml/v3"
)

// Portable are the settings of a Core that go with its data to another Core. They hold
// the content of each file and no path, so a reader with more rights than the writer
// opens nothing for it. They can hold secrets.
type Portable struct {
	// Listen is the address of a Core with only an address. It is empty when Listeners
	// has them.
	Listen    string             `json:"listen,omitzero"`
	Listeners []PortableListener `json:"listeners,omitempty"`
	Insecure  bool               `json:"insecure"`
	// AutoCert is whether the Core makes its certificate at each start.
	AutoCert bool `json:"auto_cert"`
	// The certificates of the Core and their keys. A Core without TLS has none.
	CACert   []byte `json:"ca_cert,omitempty"`
	CAKey    []byte `json:"ca_key,omitempty"`
	NodeCert []byte `json:"node_cert,omitempty"`
	NodeKey  []byte `json:"node_key,omitempty"`
	// LicenseKey is empty when the settings have no license.
	LicenseKey string `json:"license_key,omitzero"`
	// Username is the name of the root user.
	Username string `json:"username"`
	// SecretsKey is the key that encrypts the stored secrets. It is empty when the key
	// is with the data.
	SecretsKey          string   `json:"secrets_key,omitzero"`
	NoDriver            bool     `json:"no_driver"`
	EnableIntegrations  []string `json:"enable_integrations,omitempty"`
	DisableIntegrations []string `json:"disable_integrations,omitempty"`
	// The settings of the tasks in the Driver are nil when nobody set them.
	TaskOpTimeout       *string `json:"task_op_timeout,omitempty"`
	TaskPollInterval    *string `json:"task_poll_interval,omitempty"`
	TaskShutdownTimeout *string `json:"task_shutdown_timeout,omitempty"`
	TaskWorkerCount     *string `json:"task_worker_count,omitempty"`
}

// PortableListener is one listener of a listen list.
type PortableListener struct {
	Address       string `json:"address"`
	Name          string `json:"name,omitzero"`
	Advertise     bool   `json:"advertise"`
	Loopback      bool   `json:"loopback"`
	PlainLoopback bool   `json:"plain_loopback"`
	// Networks is empty when each client can connect.
	Networks []string `json:"networks,omitempty"`
	// Source is where the certificate comes from.
	Source string `json:"source,omitzero"`
	// Cert and Key are empty for a listener with the certificate of the Core.
	Cert []byte `json:"cert,omitempty"`
	Key  []byte `json:"key,omitempty"`
}

// Collect returns the portable settings of a Core with the settings v. resolve returns
// the absolute form of a path in them. Collect reads the files that the settings name.
func Collect(
	v *viper.Viper,
	resolve func(path string) (string, error),
) (Portable, error) {
	p := Portable{
		Insecure:            v.GetBool(start.FlagInsecure),
		AutoCert:            v.GetBool(cmdcert.FlagAutoCert),
		LicenseKey:          strings.TrimSpace(v.GetString(start.FlagLicenseKey)),
		Username:            v.GetString(start.FlagUsername),
		SecretsKey:          strings.TrimSpace(v.GetString(start.FlagSecretsKey)),
		NoDriver:            v.GetBool(start.FlagNoDriver),
		EnableIntegrations:  v.GetStringSlice(start.FlagEnableIntegrations),
		DisableIntegrations: v.GetStringSlice(start.FlagDisableIntegrations),
	}
	for flag, value := range p.taskSettings() {
		// A default of the older Core must not stay for good.
		if v.IsSet(flag) {
			*value = new(v.GetString(flag))
		}
	}
	files := reader{resolve: resolve}
	if p.LicenseKey == "" {
		p.LicenseKey = files.text(v.GetString(start.FlagLicenseFile))
	}
	if p.SecretsKey == "" {
		p.SecretsKey = files.text(v.GetString(start.FlagSecretsKeyFile))
	}
	if err := p.collectListeners(v, &files); err != nil {
		return Portable{}, err
	}
	if !p.Insecure {
		dir := v.GetString(cmdcert.FlagCertsDir)
		for flag, content := range map[string]*[]byte{
			cmdcert.FlagCACert:   &p.CACert,
			cmdcert.FlagCAKey:    &p.CAKey,
			cmdcert.FlagNodeCert: &p.NodeCert,
			cmdcert.FlagNodeKey:  &p.NodeKey,
		} {
			// Which of them a Core needs depends on its listeners, and Check knows.
			*content = files.optional(filepath.Join(dir, v.GetString(flag)))
		}
	}
	if files.err != nil {
		return Portable{}, files.err
	}
	return p, nil
}

// taskSettings returns where the value of each flag for the tasks is.
func (p *Portable) taskSettings() map[string]**string {
	return map[string]**string{
		start.FlagTaskOpTimeout:       &p.TaskOpTimeout,
		start.FlagTaskPollInterval:    &p.TaskPollInterval,
		start.FlagTaskShutdownTimeout: &p.TaskShutdownTimeout,
		start.FlagTaskWorkerCount:     &p.TaskWorkerCount,
	}
}

func (p *Portable) collectListeners(v *viper.Viper, files *reader) error {
	listeners, err := listener.Parse(v)
	if err != nil {
		return err
	}
	if _, isList := v.Get(listener.FlagListen).([]any); !isList {
		p.Listen = v.GetString(listener.FlagListen)
		return nil
	}
	p.Listeners = lo.Map(listeners, func(l listener.Config, _ int) PortableListener {
		return PortableListener{
			Address:       net.HostPort(l.Address, 0),
			Name:          l.Name,
			Advertise:     l.Advertise,
			Loopback:      l.Loopback,
			PlainLoopback: l.PlainLoopback,
			Networks: lo.Map(l.Networks, func(n netip.Prefix, _ int) string {
				return n.String()
			}),
			Source: l.Cert.Source,
			Cert:   files.read(l.Cert.Cert),
			Key:    files.read(l.Cert.Key),
		}
	})
	return nil
}

// reader reads files until one fails.
type reader struct {
	resolve func(path string) (string, error)
	err     error
}

// read returns the content of the file at path, or nil when path is empty.
func (r *reader) read(path string) []byte {
	if path == "" || r.err != nil {
		return nil
	}
	if path, r.err = r.resolve(path); r.err != nil {
		return nil
	}
	var content []byte
	content, r.err = os.ReadFile(filepath.Clean(path))
	return content
}

// optional is read for a file that can be missing.
func (r *reader) optional(path string) []byte {
	if r.err != nil {
		return nil
	}
	content := r.read(path)
	r.err = errors.Skip(r.err, os.ErrNotExist)
	return content
}

func (r *reader) text(path string) string {
	return strings.TrimSpace(string(encoding.TrimBOM(r.read(path))))
}

// Certificates returns the content of each certificate file by its name.
func (p Portable) Certificates() map[string][]byte {
	files := map[string][]byte{
		cert.DefaultLoaderConfig.CACertPath:   p.CACert,
		cert.DefaultLoaderConfig.CAKeyPath:    p.CAKey,
		cert.DefaultLoaderConfig.NodeCertPath: p.NodeCert,
		cert.DefaultLoaderConfig.NodeKeyPath:  p.NodeKey,
	}
	for i, l := range p.Listeners {
		files[listenerFile(i, ".crt")], files[listenerFile(i, ".key")] = l.Cert, l.Key
	}
	return lo.PickBy(files, func(_ string, content []byte) bool {
		return len(content) > 0
	})
}

func listenerFile(i int, ext string) string {
	return "listener-" + strconv.Itoa(i+1) + ext
}

// Check returns the error of a Core that starts with p, as far as that comes before the
// Core opens its data and its ports.
func (p Portable) Check() error {
	_, err := Adopt([]byte("{}\n"), "data", &p, "certs")
	return err
}

// Adopt returns the config data of a Core, changed so that the Core works on with a
// copy of the data of an older Core. The copy is in the folder dir. p has the settings
// of the older Core, or is nil when nobody knows them, and then the Core keeps its own.
// With TLS, the Core reads the Certificates of p from the folder certs, which need not
// be there yet. Adopt returns the error of a Core that cannot start with the settings
// in p.
func Adopt(data []byte, dir string, p *Portable, certs string) ([]byte, error) {
	f, err := parse(data)
	if err != nil {
		return nil, err
	}
	root := f.root()
	setValue(root, start.FlagData, dir, "!!str")
	// The password and the key are with the data, and each of these would win over
	// them.
	for _, key := range []string{
		start.FlagPassword, start.FlagSecretsKey, start.FlagSecretsKeyFile,
	} {
		remove(root, key)
	}
	if p == nil {
		return f.bytes()
	}
	if err = p.apply(root, certs); err != nil {
		return nil, err
	}
	if data, err = f.bytes(); err != nil {
		return nil, err
	}
	if err = p.check(data, certs); err != nil {
		return nil, err
	}
	return data, nil
}

// IsLoopback reports whether only programs on the computer can reach a Core with the
// config data.
func IsLoopback(data []byte) (bool, error) {
	v, err := readConfig(data)
	if err != nil {
		return false, err
	}
	listeners, err := listener.Parse(v)
	return err == nil && listeners.Loopback(), err
}

// apply sets the settings in the mapping node root.
func (p Portable) apply(root *yaml.Node, certs string) error {
	set(root, start.FlagInsecure, p.Insecure)
	set(root, cmdcert.FlagAutoCert, p.AutoCert && !p.Insecure)
	set(root, start.FlagNoDriver, p.NoDriver)
	setValue(root, start.FlagUsername, p.Username, "!!str")
	if p.LicenseKey != "" {
		setValue(root, start.FlagLicenseKey, p.LicenseKey, "!!str")
		remove(root, start.FlagLicenseFile)
	}
	for flag, value := range p.taskSettings() {
		if *value != nil {
			setValue(root, flag, **value, "!!str")
		}
	}
	lists := map[string][]string{
		start.FlagEnableIntegrations:  p.EnableIntegrations,
		start.FlagDisableIntegrations: p.DisableIntegrations,
	}
	for flag, values := range lists {
		if len(values) == 0 {
			remove(root, flag)
		} else if err := put(root, flag, values); err != nil {
			return err
		}
	}
	if !p.Insecure {
		setValue(root, cmdcert.FlagCertsDir, certs, "!!str")
		for _, flag := range []string{
			cmdcert.FlagCACert, cmdcert.FlagCAKey,
			cmdcert.FlagNodeCert, cmdcert.FlagNodeKey,
		} {
			remove(root, flag)
		}
	}
	if len(p.Listeners) == 0 {
		// A Core serves each network at an address that stands alone, whatever its
		// host is, as each earlier one did.
		return put(root, listener.FlagListen, p.Listen)
	}
	return put(root, listener.FlagListen, p.listenList(certs))
}

func (p Portable) listenList(certs string) []map[string]any {
	list := make([]map[string]any, len(p.Listeners))
	for i, l := range p.Listeners {
		item := map[string]any{keyAddress: l.Address}
		if l.Name != "" {
			item["name"] = l.Name
		}
		for key, isOn := range map[string]bool{
			"advertise":      l.Advertise,
			keyLoopback:      l.Loopback,
			keyPlainLoopback: l.PlainLoopback,
		} {
			if isOn {
				item[key] = true
			}
		}
		if len(l.Networks) > 0 {
			item[keyNetworks] = l.Networks
		}
		source := map[string]any{keySource: l.Source}
		// The Core joins the folder and the name of its own files in the same way.
		if len(l.Cert) > 0 {
			source["cert"] = path.Join(certs, listenerFile(i, ".crt"))
		}
		if len(l.Key) > 0 {
			source["key"] = path.Join(certs, listenerFile(i, ".key"))
		}
		if l.Source != "" {
			item[keyCert] = source
		}
		list[i] = item
	}
	return list
}

// check returns the error of a Core that starts with the config data and the
// certificates of p in the folder certs.
func (p Portable) check(data []byte, certs string) error {
	if p.SecretsKey != "" {
		if _, err := secret.ParseEncryptionKey(p.SecretsKey); err != nil {
			return errors.Wrap(err, "the key of the stored secrets is not valid")
		}
	}
	mem := xfs.NewMem()
	if _, err := mem.Sub(certs); err != nil {
		return err
	}
	if err := p.WriteCertificates(mem, certs); err != nil {
		return err
	}
	v, err := readConfig(data)
	if err != nil {
		return err
	}
	return start.Check(v, mem)
}

// WriteCertificates writes the Certificates to new files in the folder certs of fsys,
// and syncs them. The folder must exist.
func (p Portable) WriteCertificates(fsys xfs.FS, certs string) error {
	for name, content := range p.Certificates() {
		if err := writeFile(fsys, path.Join(certs, name), content); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(fsys xfs.FS, name string, content []byte) (err error) {
	f, err := fsys.Open(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if _, err = f.Write(content); err != nil {
		return err
	}
	return f.Sync()
}

// put sets the value of key in the mapping node, and keeps the comments of both.
func put(node *yaml.Node, key string, value any) error {
	var encoded yaml.Node
	if err := encoded.Encode(value); err != nil {
		return err
	}
	if old := find(node, key); old != nil {
		encoded.HeadComment = old.HeadComment
		encoded.LineComment = old.LineComment
		encoded.FootComment = old.FootComment
		*old = encoded
		return nil
	}
	node.Content = append(node.Content, text(key), &encoded)
	return nil
}
