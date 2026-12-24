// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"time"

	"github.com/samber/lo"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// MaxLogCopy is the most bytes of the log that a support file or a copy of the log
// holds.
const MaxLogCopy = 10 << 20

// SupportFileConfig says where SupportFile finds what it collects.
type SupportFileConfig struct {
	// ConfigPath is the path of the config file of the Core.
	//
	// [OPTIONAL] - Empty for a Core that has none.
	ConfigPath string
	// ReadLog returns the end of the log of the Core, up to a number of bytes.
	//
	// [REQUIRED]
	ReadLog func(limit int) ([]byte, error)
	// CrashLogPath is the path of the crash log.
	//
	// [OPTIONAL] - Empty when the Core keeps none.
	CrashLogPath string
	// StateDir is the state folder.
	//
	// [OPTIONAL] - Empty when the Core has none.
	StateDir string
	// Data is the folder that holds the data of the Core.
	//
	// [OPTIONAL] - Empty for a Core that keeps its data in memory.
	Data string
	// Describe returns the state of the service in the operating system, as text.
	//
	// [OPTIONAL] - Defaults to nil, which leaves that state out.
	Describe func() (string, error)
	// Clock tells when the support file was made.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

var _ config.Config[SupportFileConfig] = SupportFileConfig{}

// Override implements config.Config.
func (c SupportFileConfig) Override(other SupportFileConfig) SupportFileConfig {
	c.ConfigPath = override.String(c.ConfigPath, other.ConfigPath)
	c.ReadLog = override.Nil(c.ReadLog, other.ReadLog)
	c.CrashLogPath = override.String(c.CrashLogPath, other.CrashLogPath)
	c.StateDir = override.String(c.StateDir, other.StateDir)
	c.Data = override.String(c.Data, other.Data)
	c.Describe = override.Nil(c.Describe, other.Describe)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c SupportFileConfig) Validate() error {
	v := validate.New()
	v.NotNil("read_log", c.ReadLog)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// summary is the file at the head of a support file.
type summary struct {
	Created string `json:"created"`
	Version string `json:"version"`
	System  string `json:"system"`
	// FreeSpace is in bytes.
	FreeSpace telem.Size `json:"free_space,omitzero"`
	// Backups are the backups that the updates of the Core made, oldest first.
	Backups []backupSummary `json:"backups"`
	// Problems are the parts that the support file does not have, and why.
	Problems []string `json:"problems"`
}

type backupSummary struct {
	Created string `json:"created"`
	Version string `json:"version"`
}

// SupportFile returns the files that help a person to find out why a Core does not do
// what it should: a summary, the config file, the state folder, the state of the
// service, the end of the log, and the crash log. It holds no secret of the config
// file. The summary names each part that SupportFile cannot read, so a Core that works
// badly still gets a support file.
func SupportFile(cfgs ...SupportFileConfig) (zip.Files, error) {
	cfg, err := config.New(SupportFileConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	c := collection{files: make(zip.Files)}
	c.summary = summary{
		Created:  cfg.Clock.Now().UTC().Format(time.RFC3339),
		Version:  version.Full(),
		System:   system(),
		Backups:  []backupSummary{},
		Problems: []string{},
	}
	var secrets redactor
	if cfg.ConfigPath != "" {
		c.add("config.yaml", func() (config []byte, err error) {
			if config, err = os.ReadFile(filepath.Clean(cfg.ConfigPath)); err != nil {
				return nil, err
			}
			config, secrets, err = redactConfig(config)
			return config, err
		})
	}
	c.add("logs/synnax.log", func() ([]byte, error) { return cfg.ReadLog(MaxLogCopy) })
	if cfg.CrashLogPath != "" {
		c.add("logs/"+CrashLogFile, func() ([]byte, error) {
			return ReadLog(cfg.CrashLogPath, MaxLogCopy)
		})
	}
	if cfg.Describe != nil {
		c.add("service.txt", func() ([]byte, error) {
			text, err := cfg.Describe()
			return []byte(text), err
		})
	}
	if cfg.StateDir != "" {
		c.addState(cfg.StateDir)
	}
	if cfg.Data != "" {
		c.addData(cfg.Data)
	}
	if c.files["summary.json"], err = json.Marshal(
		c.summary,
		jsontext.WithIndent("  "),
	); err != nil {
		return nil, err
	}
	return lo.MapValues(c.files, func(data []byte, _ string) []byte {
		return secrets.redact(data)
	}), nil
}

// collection is a support file that SupportFile builds.
type collection struct {
	files   zip.Files
	summary summary
}

// fail notes that the support file does not have name because of err.
func (c *collection) fail(name string, err error) {
	c.summary.Problems = append(c.summary.Problems, name+": "+err.Error())
}

// add adds the bytes that read returns as the file name, unless there are none.
func (c *collection) add(name string, read func() ([]byte, error)) {
	data, err := read()
	if err != nil {
		c.fail(name, err)
	}
	if len(data) > 0 {
		c.files[name] = data
	}
}

// addState adds the files of the state folder dir.
func (c *collection) addState(dir string) {
	const name = "state"
	if ok, err := trusted(dir, true); err != nil || !ok {
		if err != nil {
			c.fail(name, err)
		}
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.fail(name, err)
		}
		return
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		c.fail(name, err)
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && filepath.Ext(entry.Name()) == ".json" {
			c.add(path.Join(name, entry.Name()), func() ([]byte, error) {
				return root.ReadFile(entry.Name())
			})
		}
	}
	if err = root.Close(); err != nil {
		c.fail(name, err)
	}
}

// addData adds what the summary tells about the data in the folder dir.
func (c *collection) addData(dir string) {
	var err error
	if c.summary.FreeSpace, err = freeSpace(dir); err != nil {
		c.fail("free space", err)
	}
	backups, err := listBackups(dir)
	if err != nil {
		c.fail("backups", err)
	}
	for _, b := range backups {
		c.summary.Backups = append(c.summary.Backups, backupSummary{
			Created: b.Time.Time().UTC().Format(time.RFC3339),
			Version: b.Version,
		})
	}
}

// system returns the operating system and the processor of this computer.
func system() string {
	name := runtime.GOOS
	if platform, _, release, err := host.PlatformInformation(); err == nil {
		name = platform + " " + release
	}
	return name + " " + runtime.GOARCH
}

// freeSpace returns the free space on the disk that holds dir.
func freeSpace(dir string) (telem.Size, error) {
	usage, err := disk.Usage(dir)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to read the free space of %s", dir)
	}
	return telem.Size(usage.Free), nil
}

// listBackups returns the backups in the data folder dir, oldest first.
func listBackups(dir string) ([]Backup, error) {
	backups, err := storage.NewBackups(storage.BackupsConfig{Dirname: dir})
	if err != nil {
		return nil, err
	}
	list, err := backups.List()
	return lo.Map(list, func(b storage.Backup, _ int) Backup {
		return Backup{Time: telem.NewTimeStamp(b.Time), Version: b.Version}
	}), err
}
