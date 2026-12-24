// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
)

// newSupportFileCmd returns the command that saves a support file.
func newSupportFileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "support-file [path]",
		Short: "Save a file that helps to find a problem of the Core",
		Long: "Saves one .zip file with what helps to find a problem of the Core: its " +
			"version, the state of the service, the last 10 MB of the log, the crash " +
			"log, the backups that updates made, the free disk space, and the config " +
			"file with each secret removed. Run the command as an administrator. The " +
			"file goes to the current folder unless you give a path. The command " +
			"replaces no file, and it sends nothing.",
		Example: "synnax service support-file support.zip",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			c.SilenceUsage = true
			data, err := supportFile()
			if err != nil {
				return err
			}
			path := "synnax-support-" + time.Now().Format("20060102-150405") + ".zip"
			if len(args) > 0 {
				path = args[0]
			}
			if err = saveNew(path, data); err != nil {
				return errors.Wrap(err, "failed to save the support file")
			}
			c.Printf("Saved the support file to %s.\n", path)
			return nil
		},
	}
	answerData(cmd, supportFile)
	return cmd
}

// supportFile returns the support file of the Core service. It also works when the Core
// does not run.
func supportFile() ([]byte, error) {
	if err := requireAdministrator(); err != nil {
		return nil, err
	}
	info, statusErr := status()
	cfg := installation.SupportFileConfig{
		ConfigPath: info.ConfigPath,
		ReadLog: func(limit int) ([]byte, error) {
			return readLog(info.LogFile, limit)
		},
		StateDir: stateDir(),
		Data:     info.DataDir,
		Describe: func() (string, error) { return describe(info), statusErr },
	}
	if info.LogFile != "" {
		cfg.CrashLogPath = filepath.Join(
			filepath.Dir(info.LogFile),
			installation.CrashLogFile,
		)
	}
	files, err := installation.SupportFile(cfg)
	if err != nil {
		return nil, err
	}
	return zip.Codec.Encode(files)
}

// describeStatus reads the status of the Core service and returns it as text.
func describeStatus() (string, error) {
	info, err := status()
	return describe(info), err
}

func describe(info StatusInfo) string {
	var out strings.Builder
	c := &cobra.Command{}
	c.SetOut(&out)
	FormatStatus(c, info)
	return installation.PlainText(out.String())
}

// saveNew writes data to a new file at path, which on Linux and macOS only the caller
// can read. It fails when something is at path.
func saveNew(path string, data []byte) error {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	err = saveNewIn(dir, filepath.Base(path), data)
	return errors.Combine(err, dir.Close())
}

func saveNewIn(dir *os.Root, name string, data []byte) error {
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Combine(
		errors.Combine(err, giveToCaller(f)),
		f.Close(),
	); err != nil {
		return errors.Combine(err, dir.Remove(name))
	}
	return nil
}
