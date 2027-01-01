// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package restore provides the command that rebuilds a lost Core from its backup.
package restore

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/cmd/confirm"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/cluster"
	layer "github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
)

const longText = `Rebuilds a lost Core from a backup of its metadata, in an empty data folder. The Core
then has the records, the users, and the identity of the Core that made the backup.
Stop the Core first. Without --data, the command uses the data directory of the Core
service, if there is one.

Give the secrets.key file of the old Core with --secrets-key-file. Without it, the first
start clears the value of every stored secret and the password of every user, and a
person must set them again. The first start also turns off the auto start of every task.

To go back to a backup that an update made, run synnax update undo.`

// Only the flags set these, never an environment variable or a configuration file:
// there, secrets-key-file names the key of the Core that starts, and yes would skip the
// question.
const (
	flagSecretsKeyFile = "secrets-key-file"
	flagYes            = "yes"
)

// NewCmd returns the command that rebuilds a lost Core from its backup.
func NewCmd() *cobra.Command {
	var (
		yes     bool
		keyFile string
	)
	cmd := &cobra.Command{
		Use:   "restore <file>",
		Short: "Rebuild a lost Core from its backup",
		Long:  longText,
		Example: "synnax restore synnax-backup.tar --secrets-key-file old/secrets.key\n" +
			"synnax restore synnax-backup.tar --secrets-key-file old/secrets.key " +
			"--data /mnt/ssd1",
		Args: cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlag(
				start.FlagData,
				cmd.Flags().Lookup(start.FlagData),
			)
		},
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			cmd.SilenceUsage = true
			// The user of the data folder may not have access to these files.
			var key secret.EncryptionKey
			if keyFile != "" {
				if key, err = secret.ReadEncryptionKey(keyFile); err != nil {
					return err
				}
			}
			backup, err := os.Open(filepath.Clean(args[0]))
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, backup.Close()) }()
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			r := restore{
				in:      cmd.InOrStdin(),
				out:     cmd.OutOrStdout(),
				yes:     yes,
				dir:     dir,
				backup:  backup,
				key:     key,
				keyFile: keyFile,
			}
			return service.AsOwner(dir, func() error { return r.run(cmd.Context()) })
		},
	}
	start.AddDataFlag(cmd)
	cmd.Flags().StringVar(
		&keyFile,
		flagSecretsKeyFile,
		"",
		"The secrets.key file of the Core that made the backup",
	)
	cmd.Flags().BoolVar(&yes, flagYes, false, "Restore without asking")
	return cmd
}

// noticeText says what a restore does, before the question. Its verb takes the path of
// the data folder.
const noticeText = `This puts the backup into %s.

The backup does not hold:
  - the samples of the channels
  - the configuration file
  - the TLS certificate and its authority
  - the folder of file secrets
  - a license for this machine

The first start turns off the auto start of every task. A Driver that never stopped
keeps its running tasks, and writes to this Core when it connects.

This Core takes the identity of the Core that made the backup. Two Cores with one
identity damage each other's data.
`

// lostKeyText says what a restore with no key file costs, before the question.
const lostKeyText = `
You gave no secrets.key file. The first start then clears what only that key opens:
  - the value of every stored secret, such as the password of a device
  - the password of every user

The secrets and the users stay, and API keys still work. Each value and each password
must be set again. If you can still get the file, stop here, and run the command again
with --secrets-key-file.
`

const question = "Is the old Core off, and will it stay off?"

type restore struct {
	in           io.Reader
	out          io.Writer
	backup       *os.File
	dir, keyFile string
	key          secret.EncryptionKey
	yes          bool
}

func (r restore) run(ctx context.Context) error {
	var asked error
	keyPath := filepath.Join(r.dir, start.SecretsKeyFilename)
	done, err := storage.Rebuild(ctx, storage.RebuildConfig{
		Backup: r.backup,
		Confirm: func() (agreed bool) {
			if _, asked = fmt.Fprintf(r.out, noticeText, r.dir); asked != nil {
				return false
			}
			if r.keyFile == "" {
				if _, asked = fmt.Fprint(r.out, lostKeyText); asked != nil {
					return false
				}
			}
			agreed, asked = confirm.Ask(r.in, r.out, r.yes, question)
			return agreed
		},
		CheckStore:  r.checkKey,
		ChangeStore: r.change,
		WriteKeyFile: func() error {
			if r.keyFile == "" {
				return nil
			}
			return secret.WriteEncryptionKey(keyPath, r.key)
		},
		KeyFilename: start.SecretsKeyFilename,
	}, storage.LayerConfig{Dirname: r.dir, Version: version.Get()})
	if errors.Is(err, storage.ErrInvalidBackup) {
		err = errors.Wrapf(
			err,
			"%s is not a complete backup of a Core. A backup that an update made goes "+
				"back with `synnax update undo`",
			r.backup.Name(),
		)
	}
	if err = errors.Join(err, asked); err != nil {
		return err
	}
	if !done {
		_, err = fmt.Fprintln(r.out, "\nChanged nothing.")
		return err
	}
	if r.keyFile == "" {
		_, err = fmt.Fprintf(
			r.out,
			"\nRestored the backup. The Core can start.\nIts first start sets the "+
				"password of the root user from --%s, or writes a new one to %s.\n",
			start.FlagPassword,
			filepath.Join(r.dir, start.RootPasswordFilename),
		)
		return err
	}
	_, err = fmt.Fprintf(
		r.out,
		"\nRestored the backup. The Core can start.\nThe secrets key is in %s. If the "+
			"configuration of this Core sets --%s or --%s, the Core uses that key "+
			"instead, so it must be the same key.\nThe file %s is still there.\n",
		keyPath,
		start.FlagSecretsKey,
		start.FlagSecretsKeyFile,
		r.keyFile,
	)
	return err
}

// change prepares store for the first start of the restored Core. With no key file, it
// starts the reset of the secrets key, which that start finishes under its own key.
func (r restore) change(ctx context.Context, store kv.DB) error {
	if err := skipLostKeys(ctx, store); err != nil {
		return err
	}
	if r.keyFile != "" {
		return nil
	}
	// The reset drops each data key, so the key that it takes opens nothing later.
	return layer.ResetSecretsKey(ctx, gorp.Wrap(store), secret.NewEncryptionKey())
}

// skipLostKeys raises the key counters in store past the keys that the lost Core could
// give after it made the backup.
func skipLostKeys(ctx context.Context, store kv.DB) error {
	// The identity is in each backup of a Core that started, so this only reads it.
	id, err := cluster.OpenIdentity(ctx, store, "")
	if err != nil {
		return err
	}
	if err = channel.SkipLostKeys(ctx, store, id.HostKey); err != nil {
		return err
	}
	return rack.SkipLostKeys(ctx, store, id.HostKey)
}

// checkKey returns an error when the key does not open the secrets of store.
func (r restore) checkKey(ctx context.Context, store kv.DB) error {
	if r.keyFile == "" {
		return nil
	}
	return errors.Wrapf(
		secret.CheckEncryptionKey(ctx, gorp.Wrap(store), r.key),
		"%s does not open the secrets of this backup",
		r.keyFile,
	)
}
