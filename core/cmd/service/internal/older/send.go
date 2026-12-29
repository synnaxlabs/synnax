// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package older

import (
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ErrInUse is returned when a Core works with the data, and may not be stopped.
var ErrInUse = errors.New("a Core works with this data now")

// ErrOutput is returned when nobody reads the data any more.
var ErrOutput = errors.New("nobody reads the data")

// output marks the error of each write with ErrOutput.
type output struct{ io.Writer }

func (o output) Write(p []byte) (int, error) {
	n, err := o.Writer.Write(p)
	return n, errors.Mark(err, ErrOutput)
}

// open returns the folder at path with what this computer knows about its Core. The
// problem is what it could not find out about that Core.
func (c Config) open(ctx context.Context, path string) (_ *folder, problem, err error) {
	f, err := c.look(ctx, candidate{path: path})
	if errors.Is(err, os.ErrPermission) {
		err = errors.Wrapf(err, "you cannot read all of %s", path)
	}
	if err != nil {
		return nil, nil, err
	}
	if f == nil {
		return nil, nil, validate.Errorf("%s does not hold the data of a Core", path)
	}
	if c.isInstalled(f) {
		return nil, nil, validate.Errorf("the installed Core uses %s already", path)
	}
	known, problem := c.ask(ctx, c.known())
	for _, k := range known {
		if f.isAt(k.path) {
			f.merge(k)
		}
	}
	if f.desktop {
		return nil, nil, validate.Errorf(
			"Synnax Desktop works with %s. Quit Synnax Desktop, and try again", path,
		)
	}
	return f, problem, nil
}

// Look returns the data of a Core in the folder at path, as Find does. It returns
// validate.ErrValidation when the folder does not hold the data of an older Core.
func Look(
	ctx context.Context,
	cfg Config,
	path string,
) (installation.OlderData, error) {
	if err := cfg.validate(); err != nil {
		return installation.OlderData{}, err
	}
	f, _, err := cfg.open(ctx, path)
	if err != nil {
		return installation.OlderData{}, err
	}
	return f.record(), nil
}

// SendConfig is how Send sends the data of an older Core.
type SendConfig struct {
	// Folder is the full path of the data folder.
	//
	// [REQUIRED]
	Folder string
	// Stop lets Send stop a Core that works with the data. Without it, Send returns
	// ErrInUse for such a Core.
	//
	// [OPTIONAL]
	Stop bool
	// Interrupt asks the Core in a process to stop, as Ctrl+C does. Send calls it at
	// most once, because a second Ctrl+C ends a Core up to 0.62 in the middle of its
	// stop.
	//
	// [REQUIRED]
	Interrupt func(process uint32) error
	// StopTimeout is how long the Core can take to stop.
	//
	// [REQUIRED]
	StopTimeout time.Duration
	// CheckRoom returns an error when the disk of the installed Core has no room for
	// the data.
	//
	// [OPTIONAL] - Defaults to no check.
	CheckRoom func(size telem.Size) error
	// Config says where Send looks for the Core and its settings.
	//
	// [REQUIRED]
	Config
}

func (c SendConfig) validate() error {
	v := validate.New()
	v.Exec(c.Config.validate)
	v.NotEmptyString("folder", c.Folder)
	v.NotNil("interrupt", c.Interrupt)
	v.Positive("stop_timeout", c.StopTimeout)
	return v.Error()
}

// Send stops the Core that works with the data in a folder, and writes the data to w
// with the settings of that Core, for storage.OpenStream. It keeps each Core away from
// the data until it returns, and changes nothing in the folder. It does not start the
// older Core again.
//
// Before it stops the Core, Send returns the errors that it can know: data that cannot
// go in a stream, no room, and settings that the installed Core cannot start with. The
// stream has no settings when neither a Core that works with the data nor a config file
// names the folder.
func Send(ctx context.Context, w io.Writer, cfg SendConfig) (err error) {
	if err = cfg.validate(); err != nil {
		return err
	}
	f, problem, err := cfg.open(ctx, cfg.Folder)
	if err != nil {
		return err
	}
	var note []byte
	if f.settings != nil {
		portable, err := f.settings.portable()
		if err == nil {
			err = portable.Check()
		}
		if err != nil {
			return errors.Wrap(
				err, "the installed Core cannot use the settings of the older Core",
			)
		}
		if note, err = json.Marshal(portable); err != nil {
			return err
		}
	} else if problem != nil {
		// The new Core would silently get another address than the older one.
		return errors.Wrap(problem, "the settings of the older Core are not known")
	}
	extent, err := storage.Measure(cfg.Folder)
	if err != nil {
		return err
	}
	if cfg.CheckRoom != nil {
		if err = cfg.CheckRoom(extent.Size); err != nil {
			return err
		}
	}
	source, err := cfg.stop(ctx, f)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, source.Close()) }()
	return source.Send(ctx, output{Writer: w}, note)
}

// stopInterval is the time between two looks at a Core that stops.
const stopInterval = 100 * time.Millisecond

// stop stops the Core that works with the data in f, and locks the data.
func (c SendConfig) stop(ctx context.Context, f *folder) (*storage.Source, error) {
	source, err := storage.OpenSource(c.Folder)
	if !errors.Is(err, storage.ErrLocked) {
		return source, err
	}
	if !c.Stop {
		return nil, ErrInUse
	}
	// The Core can be another one by now, and a wrong process must not get the stop.
	holder, err := readLock(filepath.Join(c.Folder, "kv", "LOCK"))
	if err != nil {
		return nil, err
	}
	process := holder.process
	if process == nil {
		process = f.process
	}
	if process == nil {
		return nil, errors.New(
			"another user or an administrator started the Core that works with this " +
				"data. Stop that Core, and try again",
		)
	}
	if err = c.Interrupt(*process); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, c.StopTimeout, errors.Newf(
		"the older Core did not stop in %s. Stop it, and try again", c.StopTimeout,
	))
	defer cancel()
	ticker := time.NewTicker(stopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-ticker.C:
		}
		source, err = storage.OpenSource(c.Folder)
		if !errors.Is(err, storage.ErrLocked) {
			return source, err
		}
	}
}
