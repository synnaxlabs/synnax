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

Give the secrets.key file of the old Core, or put it in the data folder. When the first
start does not have that key, it clears the value of every stored secret and the password
of every user. The first start also turns off the auto start of every task.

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

// lostKeyText says what a restore without the key of the backup costs, before the
// question. The command does not know the settings of the Core that starts.
const lostKeyText = `
Unless the settings of this Core give the secrets key of the old Core, its first start
clears:
  - the value of every stored secret, such as the password of a device or the API key
    of a link
  - the password of every user

The secrets and the users stay, and so do the API keys that log in to this Core. If you
can still get the secrets.key file of the old Core, answer no, and give it to this
command with --secrets-key-file.
`

const question = "Is the old Core off, and will it stay off?"

type restore struct {
	in     io.Reader
	out    io.Writer
	backup *os.File
	dir    string
	// keyFile is the file of --secrets-key-file, or "" with no flag.
	keyFile string
	key     secret.EncryptionKey
	yes     bool
	// keyText says before the question what the restore found out about the key. It is
	// empty when a person gave the key.
	keyText string
	// isKeyLost is whether nobody gave the key of the backup and the data folder does
	// not hold it.
	isKeyLost bool
}

func (r *restore) run(ctx context.Context) error {
	keyPath := filepath.Join(r.dir, start.SecretsKeyFilename)
	if err := r.findKey(keyPath); err != nil {
		return err
	}
	done, err := r.rebuild(ctx, keyPath)
	if err != nil {
		return err
	}
	if !done {
		_, err = fmt.Fprintln(r.out, "\nChanged nothing.")
		return err
	}
	return r.sayRestored(keyPath)
}

// findKey reads the key at keyPath when a person gave none. With no file there, the key
// of the backup is lost.
func (r *restore) findKey(keyPath string) error {
	if r.keyFile != "" {
		return nil
	}
	var err error
	r.key, err = secret.ReadEncryptionKey(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		r.isKeyLost, r.keyText = true, lostKeyText
		return nil
	}
	return err
}

// rebuild asks the person, and puts the backup into the data folder after a yes. It
// returns whether it did.
func (r *restore) rebuild(ctx context.Context, keyPath string) (bool, error) {
	var asked error
	done, err := storage.Rebuild(ctx, storage.RebuildConfig{
		Backup: r.backup,
		Confirm: func() (agreed bool) {
			_, asked = fmt.Fprintf(r.out, noticeText+"%s", r.dir, r.keyText)
			if asked != nil {
				return false
			}
			agreed, asked = confirm.Ask(r.in, r.out, r.yes, question)
			return agreed
		},
		CheckStore: func(ctx context.Context, store kv.DB) error {
			return r.checkKey(ctx, store, keyPath)
		},
		ChangeStore: r.change,
		WriteKeyFile: func() error {
			if r.isKeyLost {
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
	return done, errors.Join(err, asked)
}

// sayRestored says which secrets key the Core that starts next needs.
func (r *restore) sayRestored(keyPath string) error {
	if r.isKeyLost {
		_, err := fmt.Fprintf(
			r.out,
			"\nRestored the backup. The Core can start.\nUnless the settings of this "+
				"Core give the secrets key of the old Core, its first start clears the "+
				"secrets and the passwords.\nIt then sets the password of the root "+
				"user from --%s, or writes a new one to %s.\n",
			start.FlagPassword,
			filepath.Join(r.dir, start.RootPasswordFilename),
		)
		return err
	}
	if _, err := fmt.Fprintf(
		r.out,
		"\nRestored the backup. The Core can start.\nThe secrets key is in %s. If the "+
			"configuration of this Core sets --%s or --%s, the Core uses that key "+
			"instead, so it must be the same key.\n",
		keyPath,
		start.FlagSecretsKey,
		start.FlagSecretsKeyFile,
	); err != nil || r.keyFile == "" {
		return err
	}
	_, err := fmt.Fprintf(r.out, "The file %s is still there.\n", r.keyFile)
	return err
}

// change prepares store for the first start. Without the key of the backup, it allows
// that start to reset the secrets key. The start decides, because its settings can give
// the key of the backup.
func (r *restore) change(ctx context.Context, store kv.DB) error {
	if err := skipLostKeys(ctx, store); err != nil || !r.isKeyLost {
		return err
	}
	return secret.AllowReset(ctx, store)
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

// checkKey returns an error when the key that a person gave does not open the secrets
// of store. With no such key, it finds out whether the key at keyPath opens them.
func (r *restore) checkKey(ctx context.Context, store kv.DB, keyPath string) error {
	if r.isKeyLost {
		return nil
	}
	err := secret.CheckEncryptionKey(ctx, gorp.Wrap(store), r.key)
	if r.keyFile != "" {
		return errors.Wrapf(
			err,
			"%s does not open the secrets of this backup",
			r.keyFile,
		)
	}
	if err == nil {
		r.keyText = "\nThe file " + keyPath + " opens the secrets of this backup.\n"
		return nil
	}
	if !errors.Is(err, secret.ErrKeyMismatch) {
		return err
	}
	r.isKeyLost = true
	r.keyText = "\nThe file " + keyPath + " does not open the secrets of this " +
		"backup.\n" + lostKeyText
	return nil
}
