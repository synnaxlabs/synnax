// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

// uploadKeyPrefix starts the key of the status of every upload.
const uploadKeyPrefix = "sift_upload:"

// UploadStatus is the status of an upload to Sift.
type UploadStatus = status.Status[UploadDetails]

type uploadArgs struct {
	// Environment is the key of the Sift environment to send to.
	Environment environment.Key `json:"environment"`
	// Range is the key of the range whose data to send. An upload of a range makes a
	// Sift run of it.
	Range *ranger.Key `json:"range"`
	// TimeRange is the span of data to send when there is no range.
	TimeRange *telem.TimeRange `json:"time_range"`
	// Channels are the channels to send.
	Channels []channel.Key `json:"channels"`
	// Asset is the name of the Sift asset that receives the data.
	Asset string `json:"asset"`
}

func (a uploadArgs) validate() error {
	v := validate.New()
	v.Ternary("environment", a.Environment == uuid.Nil(), "required")
	hasRange, hasSpan := a.Range != nil, a.TimeRange != nil
	v.Ternary("range", !hasRange && !hasSpan, "a range or a time range is required")
	v.Ternary("time_range", hasRange && hasSpan, "cannot be set with a range")
	v.NotEmptySlice("channels", a.Channels)
	v.NotEmptyString("asset", a.Asset)
	return v.Error()
}

type uploadResult struct {
	// Status is the key of the status of the upload.
	Status status.Key `json:"status"`
}

// queueUpload decodes and validates the arguments of an upload command, then writes
// the pending status of the upload, which the uploader of the rack picks up.
func queueUpload(
	ctx context.Context,
	cfg FactoryConfig,
	rk rack.Key,
	raw msgpack.EncodedJSON,
) (status.Key, error) {
	var args uploadArgs
	if err := raw.Unmarshal(&args); err != nil {
		return "", errors.Wrap(err, "invalid arguments")
	}
	if err := args.validate(); err != nil {
		return "", err
	}
	e, err := retrieveEnvironment(ctx, cfg, args.Environment, rk)
	if err != nil {
		return "", err
	}
	if err = ingest.Validate(ctx, cfg.DB, cfg.Channel, args.Channels); err != nil {
		return "", err
	}
	name, tr, err := uploadSpan(ctx, cfg, args)
	if err != nil {
		return "", err
	}
	s := UploadStatus{
		Key:     uploadKeyPrefix + uuid.NewV7().String(),
		Name:    name,
		Variant: status.VariantLoading,
		Message: "Waiting to upload to Sift",
		Time:    telem.Now(),
		Details: UploadDetails{
			Device:    e.Key,
			Range:     args.Range,
			TimeRange: tr,
			Channels:  args.Channels,
			Asset:     args.Asset,
		},
	}
	if err = cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return cfg.Status.NewWriter(tx).Set(ctx, &s)
	}); err != nil {
		return "", err
	}
	return s.Key, nil
}

// uploadSpan returns the name of the upload of args and the span of data to send, up
// to now.
func uploadSpan(
	ctx context.Context,
	cfg FactoryConfig,
	args uploadArgs,
) (string, telem.TimeRange, error) {
	// An upload of a plain time span takes the name of its asset.
	name, subject := args.Asset, "time range"
	var tr telem.TimeRange
	if args.TimeRange != nil {
		tr = *args.TimeRange
	}
	if args.Range != nil {
		var rng ranger.Range
		if err := cfg.Ranger.NewRetrieve().
			Where(ranger.MatchKeys(*args.Range)).
			Entry(&rng).
			Exec(ctx, cfg.DB); err != nil {
			return "", telem.TimeRange{}, err
		}
		name, subject, tr = rng.Name, "range "+rng.Name, rng.TimeRange
	}
	// A span that has not ended sends the data written so far.
	now := telem.Now()
	if tr.Start > now {
		return "", telem.TimeRange{}, validate.Errorf(
			"%s starts in the future, so it has no data yet",
			subject,
		)
	}
	tr.End = min(tr.End, now)
	if tr.Span() <= 0 {
		return "", telem.TimeRange{}, validate.Errorf(
			"%s has no time span to upload",
			subject,
		)
	}
	return name, tr, nil
}

// uploader runs the pending uploads to the Sift environments of one rack, one at a time
// per environment, oldest first. The pending statuses are its queue: it resumes them
// after a restart, and deleting one cancels its upload. An upload whose environment
// moves to another Core rack while it runs can run on both racks until it ends.
type uploader struct {
	cfg        FactoryConfig
	rack       rack.Key
	sCtx       signal.Context
	cancel     context.CancelFunc
	disconnect observe.Disconnect
	unwatch    observe.Disconnect
	wake       chan struct{}
	mu         sync.Mutex
	// running holds the upload in progress on each environment.
	running map[environment.Key]*upload
	// closing is set once Close stops the uploads. No upload starts after that.
	closing bool
	// uploads tracks the uploads in progress.
	uploads sync.WaitGroup
}

// errUploadStopped is the cause of an upload that Close or the delete of its status
// stops.
var errUploadStopped = errors.New("upload stopped")

type upload struct {
	key status.Key
	// stop asks the upload to save how far Sift confirmed it, then to end.
	stop context.CancelCauseFunc
}

// openUploader starts the uploader of rk. The caller must close it.
func openUploader(cfg FactoryConfig, rk rack.Key) *uploader {
	sCtx, cancel := signal.Isolated(signal.WithInstrumentation(cfg.Instrumentation))
	u := &uploader{
		cfg:     cfg,
		rack:    rk,
		sCtx:    sCtx,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		running: make(map[environment.Key]*upload),
	}
	u.disconnect = cfg.Status.Observe().OnChange(u.observe)
	u.unwatch = cfg.Environments.Observe().OnChange(u.observeEnvironments)
	u.signal()
	sCtx.Go(u.run, signal.RecoverWithErrOnPanic())
	return u
}

// Close stops every upload in progress. Each one saves how far Sift confirmed it, and
// the next uploader of the rack resumes it from there.
func (u *uploader) Close() error {
	u.disconnect()
	u.unwatch()
	u.mu.Lock()
	u.closing = true
	for _, up := range u.running {
		up.stop(errUploadStopped)
	}
	u.mu.Unlock()
	// Each upload needs its ctx until Sift confirms what it sent.
	u.uploads.Wait()
	u.cancel()
	return errors.Skip(u.sCtx.Wait(), context.Canceled)
}

func (u *uploader) signal() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// observeEnvironments wakes the uploader when a Sift environment changes, so a waiting
// upload starts on the new rack of an environment that moved.
func (u *uploader) observeEnvironments(
	_ context.Context,
	_ gorp.TxReader[environment.Key, *environment.Environment],
) {
	u.signal()
}

func (u *uploader) observe(
	_ context.Context,
	r gorp.TxReader[status.Key, *status.Status[any]],
) {
	for c := range r {
		if !strings.HasPrefix(c.Key, uploadKeyPrefix) {
			continue
		}
		if c.Kind != gorp.ChangeDelete {
			u.signal()
			continue
		}
		u.mu.Lock()
		for _, up := range u.running {
			if up.key == c.Key {
				up.stop(errUploadStopped)
			}
		}
		u.mu.Unlock()
	}
}

func (u *uploader) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-u.wake:
		}
		if err := u.schedule(ctx); err != nil && ctx.Err() == nil {
			u.cfg.L.Error("failed to start uploads to Sift", zap.Error(err))
		}
	}
}

// schedule starts the oldest pending upload of each idle environment on the rack.
func (u *uploader) schedule(ctx context.Context) error {
	// Reading under u.mu keeps an upload that finishes or is deleted meanwhile from
	// starting again.
	u.mu.Lock()
	defer u.mu.Unlock()
	// A stopped upload stays pending, so it must not start again.
	if u.closing {
		return nil
	}
	var pending []UploadStatus
	if err := u.cfg.Status.NewRetrieve[UploadDetails]().
		WherePrefix(uploadKeyPrefix).
		Where(status.MatchVariants[UploadDetails](
			status.VariantLoading,
			status.VariantWarning,
		)).
		Entries(&pending).
		Exec(ctx, u.cfg.DB); err != nil {
		return err
	}
	var envs []environment.Environment
	if err := u.cfg.Environments.NewRetrieve().
		Entries(&envs).
		Exec(ctx, u.cfg.DB); err != nil {
		return err
	}
	racks := make(map[environment.Key]rack.Key, len(envs))
	for _, e := range envs {
		racks[e.Key] = e.Rack
	}
	// Keys hold version 7 UUIDs, so key order is the order of the queue.
	slices.SortFunc(pending, func(a, b UploadStatus) int {
		return cmp.Compare(a.Key, b.Key)
	})
	for _, s := range pending {
		env := s.Details.Device
		if _, busy := u.running[env]; busy {
			continue
		}
		// An upload whose environment is gone fails on whichever rack finds it first.
		if rk, ok := racks[env]; ok && rk != u.rack {
			continue
		}
		u.start(s)
	}
	return nil
}

// start runs the upload of s. u.mu must be held.
func (u *uploader) start(s UploadStatus) {
	runCtx, stop := context.WithCancelCause(u.sCtx)
	u.running[s.Details.Device] = &upload{key: s.Key, stop: stop}
	u.uploads.Add(1)
	u.sCtx.Go(func(ctx context.Context) error {
		defer u.uploads.Done()
		defer func() {
			stop(nil)
			u.mu.Lock()
			delete(u.running, s.Details.Device)
			u.mu.Unlock()
			u.signal()
		}()
		conn, e, err := u.open(runCtx, &s)
		if err == nil {
			defer func() {
				if err := conn.Close(); err != nil {
					u.cfg.L.Warn("failed to close connection", zap.Error(err))
				}
			}()
			// The end of runCtx only stops the reads. Sift still confirms on ctx.
			release := context.AfterFunc(runCtx, e.Stop)
			err = e.Upload(ctx, s.Details.TimeRange, fromPositions(s.Details.Positions))
			release()
			// A plain time span makes no run.
			if err == nil && s.Details.Range != nil {
				err = u.setRun(runCtx, e, *s.Details.Range, s.Details.TimeRange)
			}
		}
		u.finish(runCtx, &s, err)
		return nil
	}, signal.WithKeyf("upload-%s", s.Key), signal.RecoverWithErrOnPanic())
}

// finish writes the final status of the upload. A stopped upload keeps its pending
// status so that it resumes.
func (u *uploader) finish(ctx context.Context, s *UploadStatus, err error) {
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		s.Variant = status.VariantError
		s.Message = "Failed to upload to Sift"
		s.Description = err.Error()
	default:
		s.Variant = status.VariantSuccess
		s.Message = "Uploaded to Sift"
		s.Description = uploadProgress(s.Details)
	}
	u.write(ctx, s)
}

// open connects to the environment of s and returns the engine that sends its data. The
// engine saves progress in s as Sift confirms it. The caller must close the connection.
func (u *uploader) open(
	ctx context.Context,
	s *UploadStatus,
) (*grpc.ClientConn, *ingest.Engine, error) {
	d := &s.Details
	conn, err := u.connect(ctx, d.Device)
	if err != nil {
		return nil, nil, err
	}
	uploading := func() {
		s.Variant = status.VariantLoading
		s.Message = "Uploading to Sift"
		s.Description = uploadProgress(*d)
	}
	uploading()
	u.write(ctx, s)
	retrying := func(ctx context.Context, err error) {
		s.Variant = status.VariantWarning
		s.Message = "Retrying upload to Sift"
		s.Description = err.Error()
		u.write(ctx, s)
	}
	e, err := ingest.New(ctx, ingest.Config{
		DB:                 u.cfg.DB,
		Instrumentation:    u.cfg.Child("upload"),
		Framer:             u.cfg.Framer,
		Channel:            u.cfg.Channel,
		Conn:               conn,
		Asset:              d.Asset,
		Keys:               d.Channels,
		CheckpointInterval: u.cfg.CheckpointInterval,
		Retry:              u.cfg.Retry,
		OnCheckpoint: func(ctx context.Context, cp ingest.Checkpoint) error {
			d.Positions = toPositions(cp.Positions)
			d.Samples += cp.Samples
			uploading()
			u.write(ctx, s)
			return nil
		},
		OnRetry:    retrying,
		OnRunRetry: retrying,
	})
	if err != nil {
		return nil, nil, errors.Combine(err, conn.Close())
	}
	return conn, e, nil
}

// connect opens a connection to the Sift environment with key.
func (u *uploader) connect(
	ctx context.Context,
	key environment.Key,
) (*grpc.ClientConn, error) {
	var env environment.Environment
	if err := u.cfg.Environments.NewRetrieve().
		Where(environment.MatchKeys(key)).
		Entry(&env).
		Exec(ctx, u.cfg.DB); err != nil {
		return nil, err
	}
	return connect(ctx, u.cfg, env)
}

// setRun makes the Sift run of the range with key rk, whose data in tr was uploaded.
func (u *uploader) setRun(
	ctx context.Context,
	e *ingest.Engine,
	rk ranger.Key,
	tr telem.TimeRange,
) error {
	var rng ranger.Range
	err := u.cfg.Ranger.NewRetrieve().
		Where(ranger.MatchKeys(rk)).
		Entry(&rng).
		Exec(ctx, u.cfg.DB)
	// A range deleted during the upload has no run to make.
	if errors.Is(err, query.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	tags, err := rangeTags(ctx, u.cfg, rng)
	if err != nil {
		return err
	}
	_, err = e.SetRun(ctx, ingest.Run{
		Key:       rng.Key.String(),
		Name:      rng.Name,
		TimeRange: tr,
		Tags:      tags,
	})
	return err
}

// write saves s unless its status was deleted, which cancels the upload.
func (u *uploader) write(ctx context.Context, s *UploadStatus) {
	s.Time = telem.Now()
	if err := u.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// Transactions run one at a time, so no delete lands between the check and the
		// set.
		var stored UploadStatus
		err := u.cfg.Status.NewRetrieve[UploadDetails]().
			Where(status.MatchKeys[UploadDetails](s.Key)).
			Entry(&stored).
			Exec(ctx, tx)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return u.cfg.Status.NewWriter(tx).Set(ctx, s)
	}); err != nil && ctx.Err() == nil {
		u.cfg.L.Error(
			"failed to save upload status",
			zap.String("status", s.Key),
			zap.Error(err),
		)
	}
}

func uploadProgress(d UploadDetails) string {
	return fmt.Sprintf("Sent %s to asset %s.", sampleCount(d.Samples), d.Asset)
}

// sampleCount formats n samples, with a comma between each group of three digits.
func sampleCount(n uint64) string {
	if n == 1 {
		return "1 sample"
	}
	s := strconv.FormatUint(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + " samples"
}

func toPositions(p ingest.Positions) []Position {
	positions := make([]Position, 0, len(p))
	for index, t := range p {
		positions = append(positions, Position{Index: index, Time: t})
	}
	slices.SortFunc(positions, func(a, b Position) int {
		return cmp.Compare(a.Index, b.Index)
	})
	return positions
}

func fromPositions(positions []Position) ingest.Positions {
	p := make(ingest.Positions, len(positions))
	for _, pos := range positions {
		p[pos.Index] = pos.Time
	}
	return p
}

// retrieveUploads returns the statuses of every upload, oldest first.
func retrieveUploads(
	ctx context.Context,
	db *gorp.DB,
	statuses *status.Service,
) ([]UploadStatus, error) {
	var uploads []UploadStatus
	if err := statuses.NewRetrieve[UploadDetails]().
		WherePrefix(uploadKeyPrefix).
		Entries(&uploads).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	return uploads, nil
}

// lastAsset returns the asset of the newest upload to env, or "" when there is none.
func lastAsset(
	ctx context.Context,
	db *gorp.DB,
	statuses *status.Service,
	env environment.Key,
) (string, error) {
	uploads, err := retrieveUploads(ctx, db, statuses)
	if err != nil {
		return "", err
	}
	for _, s := range slices.Backward(uploads) {
		if s.Details.Device == env {
			return s.Details.Asset, nil
		}
	}
	return "", nil
}

// rangeUploads returns the keys of the uploads of rng, newest first.
func rangeUploads(
	ctx context.Context,
	db *gorp.DB,
	statuses *status.Service,
	rng ranger.Key,
) ([]status.Key, error) {
	uploads, err := retrieveUploads(ctx, db, statuses)
	if err != nil {
		return nil, err
	}
	keys := []status.Key{}
	for _, s := range slices.Backward(uploads) {
		if s.Details.Range != nil && *s.Details.Range == rng {
			keys = append(keys, s.Key)
		}
	}
	return keys, nil
}
