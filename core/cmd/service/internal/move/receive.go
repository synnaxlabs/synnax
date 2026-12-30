// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package move

import (
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/setup"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

// ReceiveConfig describes a Core that gets the data of an older one.
type ReceiveConfig struct {
	// From is the data folder of the Core, which stays.
	//
	// [REQUIRED]
	From string
	// Open returns the stream of storage.Source.Send, with a setting.Portable as its
	// note or with none. A read of it must end soon after ctx.
	//
	// [REQUIRED]
	Open func(ctx context.Context) io.Reader
	// OpenFirewall opens or closes the firewall for the Core. undo puts it back.
	//
	// [OPTIONAL] - Nil on a computer whose firewall needs no change.
	OpenFirewall func(ctx context.Context, open bool) (undo func() error, err error)
	// Config describes the Core.
	//
	// [REQUIRED]
	Config
}

func (c ReceiveConfig) validate() error {
	v := validate.New()
	v.NotEmptyString("from", c.From)
	v.NotNil("open", c.Open)
	return v.Error()
}

// Receive makes the Core use the data and the settings of an older Core, which come in
// a stream. It writes the data to a new folder beside the one that the Core has, while
// the Core can work on, and records its progress and its result as Run does. Then it
// stops the Core, changes the config file once, and starts the Core with the new
// folder. A Core whose start is off stays stopped.
//
// When Receive fails, also because the stream ends too soon, it removes what it made.
// The Core then uses its own folder and settings again, and runs unless its start is
// off. The same holds for a Cancel before the Core stops, which is an error too. A
// stream that ends before its first byte leaves no record.
func Receive(ctx context.Context, cfg ReceiveConfig) (err error) {
	if err = cfg.validate(); err != nil {
		return err
	}
	lock, err := installation.Lock(cfg.StateDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	if err = installation.CheckMove(cfg.StateDir); err != nil {
		return err
	}
	if err = discardLast(cfg.Config, cfg.From); err != nil {
		return err
	}
	to, err := claimNext(cfg.From)
	if err != nil {
		return err
	}
	r := &receiver{
		cfg:    cfg,
		Config: cfg.Config,
		made:   []string{to},
		record: installation.Move{From: cfg.From, To: to, Older: true},
	}
	if err = record(cfg.Config, r.record); err != nil {
		return errors.Combine(err, remove(to))
	}
	return r.finish(r.receive(ctx))
}

type receiver struct {
	cfg ReceiveConfig
	mover
	// settings are nil when nobody knows the settings of the older Core.
	settings *setting.Portable
}

func (r *receiver) receive(ctx context.Context) error {
	if err := r.extract(ctx); err != nil {
		return err
	}
	r.edit = r.adopt
	// A caller that ends must not leave the Core stopped.
	return r.change(context.WithoutCancel(ctx), nothingLeft)
}

// errNothingSent marks the error of a stream that ends before its first byte, as it
// does
// when the sender cannot send the data.
var errNothingSent = errors.New("the sender sent nothing")

// sentReader knows whether any byte came.
type sentReader struct {
	io.Reader
	any bool
}

func (s *sentReader) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	s.any = s.any || n > 0
	return n, err
}

// nothingLeft holds no other start of the Core back, because the new folder has no data
// of the old one.
func nothingLeft(context.Context) (io.Closer, error) { return io.NopCloser(nil), nil }

// extract writes the data of the stream to the new folder.
func (r *receiver) extract(ctx context.Context) error {
	ctx, stop := r.untilCanceled(ctx)
	defer stop()
	// The first byte can come only after the older Core stopped.
	sent := &sentReader{Reader: r.cfg.Open(ctx)}
	stream, err := storage.OpenStream(sent)
	if err != nil {
		if !sent.any && errors.Is(err, io.ErrUnexpectedEOF) {
			err = errors.Mark(err, errNothingSent)
		}
		return cancelOr(ctx, err)
	}
	if note := stream.Note(); note != nil {
		r.settings = &setting.Portable{}
		if err = json.Unmarshal(note, r.settings); err != nil {
			return errors.Wrap(err, "failed to read the settings of the older Core")
		}
	}
	// Settings that the Core cannot use must not cost the time of the copy.
	if _, err = r.readAdopted(r.certificates()); err != nil {
		return err
	}
	own, err := setting.Read(r.ConfigPath)
	if err != nil {
		return err
	}
	r.record.Total = stream.Extent().Size
	if err = r.enter(installation.MovePhaseCopying); err != nil {
		return err
	}
	err = stream.Extract(ctx, storage.ExtractConfig{
		To:          r.record.To,
		DiskReserve: own.DiskReserve,
		OnProgress:  r.progress,
	})
	if err != nil {
		return cancelOr(ctx, err)
	}
	return cancelOr(ctx, r.writeSecrets())
}

// writeSecrets adds the files to the new folder that let the Core use the data.
func (r *receiver) writeSecrets() error {
	if r.settings != nil && r.settings.SecretsKey != "" {
		if err := secret.WriteFile(
			filepath.Join(r.record.To, start.SecretsKeyFilename),
			r.settings.SecretsKey,
		); err != nil {
			return err
		}
	}
	// With this file, the Core finds out whether its root user still has the shared
	// password. Data of a Core that made a password has the file already.
	path := filepath.Join(r.record.To, start.RootPasswordFilename)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return secret.WriteFile(path, setup.SharedPassword)
}

// readAdopted returns the config data of the Core, changed for the new folder and the
// settings of the older Core, with its certificates in the folder certs.
func (r *receiver) readAdopted(certs string) ([]byte, error) {
	old, err := os.ReadFile(filepath.Clean(r.ConfigPath))
	if err != nil {
		return nil, err
	}
	data, err := setting.Adopt(old, r.record.To, r.settings, certs)
	return data, errors.Wrap(err, "the Core cannot use the settings of the older Core")
}

// adopt writes the certificates of the older Core, opens the firewall when that Core
// served other computers, and returns the config data old with its settings.
func (r *receiver) adopt(ctx context.Context, old []byte) ([]byte, error) {
	if r.settings == nil {
		return setting.Adopt(old, r.record.To, nil, "")
	}
	certs := r.certificates()
	if len(r.settings.Certificates()) > 0 {
		dir, err := claimNext(certs)
		if err != nil {
			return nil, err
		}
		certs, r.made = dir, append(r.made, dir)
		if err = r.settings.WriteCertificates(xfs.Default, certs); err != nil {
			return nil, err
		}
	}
	data, err := setting.Adopt(old, r.record.To, r.settings, certs)
	if err != nil || r.cfg.OpenFirewall == nil {
		return data, err
	}
	loopback, err := setting.IsLoopback(data)
	if err != nil {
		return nil, err
	}
	undo, err := r.cfg.OpenFirewall(ctx, !loopback)
	if err != nil {
		return nil, errors.Wrap(err, "failed to change the firewall")
	}
	r.undo = func() error {
		return errors.Wrap(undo(), "failed to put the firewall back")
	}
	return data, nil
}

// certificates returns the folder of the service for its certificates.
func (r *receiver) certificates() string { return certificates(r.Config) }

func certificates(cfg Config) string {
	return filepath.Join(filepath.Dir(cfg.ConfigPath), "certs")
}

// discardCertificates removes each folder with certificates of an older Core that has
// the marker.
func discardCertificates(cfg Config) error {
	above := filepath.Dir(cfg.ConfigPath)
	entries, err := os.ReadDir(above)
	if err != nil {
		return err
	}
	name := filepath.Base(certificates(cfg))
	for _, e := range entries {
		if e.IsDir() && baseName(e.Name()) == name {
			if err = discard(filepath.Join(above, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// numbered matches the number that claimNext adds.
var numbered = regexp.MustCompile(` [0-9]+$`)

func baseName(name string) string { return numbered.ReplaceAllString(name, "") }

// claimNext makes a new folder with the marker beside dir. Its name is the one of dir
// and a number, such as "data 2" for "data".
func claimNext(dir string) (string, error) {
	base := filepath.Join(filepath.Dir(dir), baseName(filepath.Base(dir)))
	for i := 2; ; i++ {
		next := base + " " + strconv.Itoa(i)
		if _, err := os.Lstat(next); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		next, err := xfs.ClaimDir(next)
		if err != nil {
			return "", err
		}
		if err = mark(next); err != nil {
			return "", errors.Combine(err, remove(next))
		}
		return next, nil
	}
}
