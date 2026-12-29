// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setup finishes the first setup of an installed Core: it replaces the password
// that the Core made at its first start, or the shared one that came with the data of
// an older Core, with one that a person chose.
package setup

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/setup"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// maxPassword is the most bytes of a password. It keeps a program from filling the
	// memory.
	maxPassword = 1024
	// maxInput is the most bytes that a program sends for such a password: Windows
	// PowerShell can add two byte order marks before it and a line break after it.
	maxInput = 2*len("\ufeff") + maxPassword + len("\r\n")
)

// ReadPassword reads the new password from r, up to its end. It drops what Windows
// PowerShell adds to text in a pipe: byte order marks at the start, and one line break
// at the end. It returns a validation error for more than 1024 bytes, and for a
// password that nobody can type in the Console: one that is not UTF-8 text, or that
// holds a control character. No error of this package names a password.
func ReadPassword(r io.Reader) (string, error) {
	// One more byte tells that the input goes on.
	b, err := io.ReadAll(io.LimitReader(r, int64(maxInput)+1))
	if err != nil {
		return "", errors.Wrap(err, "failed to read the password")
	}
	password := string(encoding.TrimBOM(b))
	password = strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")
	switch {
	case len(b) > maxInput || len(password) > maxPassword:
		err = errors.Newf("Choose a password with at most %d bytes.", maxPassword)
	// UTF-16 text has a zero byte in each letter that UTF-8 writes as one byte.
	case !utf8.ValidString(password) || strings.ContainsRune(password, 0):
		err = errors.New(
			"The password did not arrive as UTF-8 text. Use `synnax service setup` " +
				"in a terminal and type the password there, or send it as UTF-8. In " +
				"PowerShell, `$OutputEncoding` sets that.",
		)
	case strings.ContainsFunc(password, unicode.IsControl):
		err = errors.New(
			"Choose a password of one line with no tab or other control character.",
		)
	default:
		return password, nil
	}
	return "", errors.Mark(err, validate.ErrValidation)
}

// Config is the installed Core that Finish sets up.
type Config struct {
	// StateDir is the state folder of the service.
	//
	// [REQUIRED]
	StateDir string
	// DataDir is the data folder of the Core. It holds the file with the old password.
	//
	// [REQUIRED]
	DataDir string
	// Username is the username of the root user.
	//
	// [REQUIRED]
	Username string
	// TrustAnchorsPEM returns the certificates that prove a Core with TLS. Nothing else
	// proves it, also no certificate that the operating system trusts.
	//
	// [REQUIRED]
	TrustAnchorsPEM func() ([]byte, error)
}

// ReadConfig returns the Core of the config file at path, with its state folder. It
// takes nothing from the environment of this process, because the SYNNAX_ variables of
// a person can name another Core.
func ReadConfig(path, stateDir string) (Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	// A person can delete the line from the file.
	v.SetDefault(start.FlagUsername, start.DefaultUsername)
	if err := start.ReadConfigFile(v); err != nil {
		return Config{}, errors.Wrap(err, "failed to read service configuration")
	}
	return Config{
		StateDir: stateDir,
		DataDir:  v.GetString(start.FlagData),
		Username: v.GetString(start.FlagUsername),
		TrustAnchorsPEM: func() ([]byte, error) {
			l, err := cert.NewLoader(
				cmdcert.BuildLoaderConfig(v, alamos.Instrumentation{}),
			)
			if err != nil {
				return nil, err
			}
			return l.TrustAnchorsPEM()
		},
	}, nil
}

// Finish replaces the old password with the one that ask returns. It calls ask only
// when a password is left to replace. It logs in to the Core with the old password,
// sets the new one through the API, and deletes the file with the old one.
//
// A Finish that stops after it set the password leaves the file. The next Finish with
// the same password deletes it. When someone set another password first, Finish changes
// nothing and returns an error that says so.
func Finish(
	ctx context.Context,
	cfg Config,
	ask func() (string, error),
) (err error) {
	// Nobody but an administrator can write to the folder, and the root keeps a link in
	// it from leading out of it.
	data, err := os.OpenRoot(cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, data.Close()) }()
	made, err := data.ReadFile(start.RootPasswordFilename)
	if errors.Is(err, fs.ErrNotExist) {
		return errDone(cfg.Username)
	}
	if err != nil {
		return err
	}
	c, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.http.CloseIdleConnections()
	password, err := ask()
	if err != nil {
		return err
	}
	if password == string(made) {
		return validate.Errorf("Choose a password that is not the old one.")
	}
	open, err := c.replace(ctx, cfg.Username, string(made), password)
	// A new password also ends each session that the old one opened.
	if errors.IsAny(err, auth.ErrInvalidCredentials, auth.ErrInvalidToken) {
		// An earlier Finish can have stopped before it deleted the file.
		open, err = c.logIn(ctx, cfg.Username, password)
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return errDone(cfg.Username)
	}
	if err != nil {
		return err
	}
	return errors.Combine(
		errors.Wrap(
			data.Remove(start.RootPasswordFilename),
			"set the password, but failed to delete the file with the old one",
		),
		errors.Wrap(
			c.logOut(ctx, open),
			"set the password, but failed to log out",
		),
	)
}

// Keep ends the first setup of a user that still has the shared password, and keeps
// that password. It does nothing when nothing is left to set up. It returns a
// validation error for a password that the Core made, because the file that Keep
// deletes can be the only place that has it.
func Keep(cfg Config) (err error) {
	data, err := os.OpenRoot(cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, data.Close()) }()
	old, err := data.ReadFile(start.RootPasswordFilename)
	if err != nil {
		return errors.Skip(err, fs.ErrNotExist)
	}
	if string(old) != setup.SharedPassword {
		return validate.Errorf(
			"The Core made the password of the user %s. Choose another.", cfg.Username,
		)
	}
	return data.Remove(start.RootPasswordFilename)
}

func errDone(username string) error {
	return errors.Newf(
		"The user %s has a password already. Log in to the Console with it.",
		username,
	)
}

// serving returns the first address of the Core that runs now.
func serving(dir string) (installation.Address, error) {
	state, err := installation.ReadState(dir)
	if err != nil {
		return installation.Address{}, err
	}
	live := false
	if state != nil {
		if live, err = state.Live(); err != nil {
			return installation.Address{}, err
		}
	}
	if !live || state.Phase != installation.PhaseRunning || len(state.Addresses) == 0 {
		return installation.Address{}, errors.New(
			"The Core does not run. Start it with `synnax service start`, then set " +
				"the password.",
		)
	}
	return state.Addresses[0], nil
}

// Prompt asks for the new password of username at the terminal, twice. read reads one
// line and does not show it.
func Prompt(
	w io.Writer,
	username string,
	read func() ([]byte, error),
) (string, error) {
	ask := func(label string) (string, error) {
		if _, err := fmt.Fprint(w, label); err != nil {
			return "", err
		}
		line, err := read()
		if err != nil {
			return "", errors.Wrap(err, "failed to read the password")
		}
		_, err = fmt.Fprintln(w)
		return string(line), err
	}
	first, err := ask(fmt.Sprintf("New password for the user %s: ", username))
	if err != nil {
		return "", err
	}
	second, err := ask("The same password again: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", validate.Errorf("The two passwords are not the same. Try again.")
	}
	return ReadPassword(strings.NewReader(first))
}
