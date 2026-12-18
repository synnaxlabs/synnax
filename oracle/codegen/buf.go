// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package codegen wraps external code generation tools (currently
// `buf generate`) with hash-based caching so generation only runs when
// its inputs change.
package codegen

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/synnaxlabs/oracle/format"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/sync/errgroup"
)

// bufGenerateStampKey is the cache key under which the proto-input stamp is stored.
const bufGenerateStampKey = "buf-generate"

// bufOutputStampKey is the cache key under which the rolled-up hash of every .pb.go /
// _grpc.pb.go file on disk is stored. Required to detect on-disk drift across
// buf-version bumps and hand edits when the input proto contents have not changed.
const bufOutputStampKey = "buf-output"

// RunBufGenerateResult is the outcome of RunBufGenerate.
type RunBufGenerateResult struct {
	// Cached is true when both input and output stamps matched and no `buf generate`
	// invocation was needed.
	Cached bool
}

// RunBufGenerate runs `buf generate` if and only if BOTH of the following match the
// previous successful run:
//
//   - the input stamp (buf configs + every .proto's bytes), and
//   - the output stamp (every .pb.go / _grpc.pb.go's bytes on disk).
//
// Verifying the input stamp alone is unsafe: a buf-version bump or a hand edit on a
// generated .pb.go leaves the on-disk file diverged from what current buf would emit,
// but with unchanged inputs the stamp keeps matching and sync silently skips. Tracking
// the output stamp too lets the cache self-heal: any drift forces a re-run.
//
// changedProtos contains repo-relative paths to generated `.proto` files that the
// format step actually wrote. When non-empty, and no other input or output changed
// since the previous successful run, the run is scoped via `--path` so protoc only
// runs over the slice that changed.
//
// After a run, formatters rewrite the outputs as FormatBufOutputs does. The output
// stamp covers the formatted bytes, so a failed format leaves it stale and forces a
// full run next time.
func RunBufGenerate(
	ctx context.Context,
	repoRoot string,
	changedProtos []string,
	formatters *format.Registry,
	cache *format.Cache,
) (RunBufGenerateResult, error) {
	inStamp, err := bufInputStamp(ctx, repoRoot)
	if err != nil {
		return RunBufGenerateResult{}, errors.Wrap(err, "compute buf input stamp")
	}
	outStamp, err := bufOutputStamp(ctx, repoRoot)
	if err != nil {
		return RunBufGenerateResult{}, errors.Wrap(err, "compute buf output stamp")
	}
	cachedIn, hitIn := cache.LookupStamp(bufGenerateStampKey)
	cachedOut, hitOut := cache.LookupStamp(bufOutputStampKey)
	outFresh := hitOut && cachedOut == outStamp
	if outFresh && hitIn && cachedIn == inStamp && len(changedProtos) == 0 {
		return RunBufGenerateResult{Cached: true}, nil
	}
	args := []string{"generate"}
	if outFresh && hitIn && onlyChanged(cachedIn, inStamp, changedProtos) {
		for _, p := range changedProtos {
			args = append(args, "--path", p)
		}
	}
	c := exec.CommandContext(ctx, "buf", args...)
	c.Dir = repoRoot
	if out, err := c.CombinedOutput(); err != nil {
		return RunBufGenerateResult{}, errors.Wrapf(
			err,
			"buf generate failed: %s",
			string(out),
		)
	}
	cache.PutStamp(bufGenerateStampKey, inStamp)
	if _, err := FormatBufOutputs(ctx, repoRoot, formatters, 0); err != nil {
		return RunBufGenerateResult{}, err
	}
	postOut, err := bufOutputStamp(ctx, repoRoot)
	if err != nil {
		return RunBufGenerateResult{}, errors.Wrap(
			err,
			"compute post-run buf output stamp",
		)
	}
	cache.PutStamp(bufOutputStampKey, postOut)
	return RunBufGenerateResult{Cached: false}, nil
}

// bufOutputStamp returns a content-derived stamp covering every .pb.go and _grpc.pb.go
// file under repoRoot. Same skip-list as bufInputStamp.
func bufOutputStamp(ctx context.Context, repoRoot string) (string, error) {
	files, err := FindPbGoFiles(repoRoot)
	if err != nil {
		return "", err
	}
	hashes, err := hashFiles(ctx, repoRoot, files)
	if err != nil {
		return "", err
	}
	rollup := sha256.New()
	for _, h := range hashes {
		rollup.Write([]byte(h))
		rollup.Write([]byte{0})
	}
	return hex.EncodeToString(rollup.Sum(nil)), nil
}

// bufInputStamp returns a content-derived stamp covering every input `buf generate`
// consults: the buf.yaml / buf.gen.yaml configs and every committed `.proto` file under
// repoRoot. It hashes the contents, not the mtimes, so a `git checkout` of the same
// bytes does not start a new generation. The stamp holds one "path:sha256" line for
// each input, so onlyChanged can tell which inputs changed.
func bufInputStamp(ctx context.Context, repoRoot string) (string, error) {
	var lines []string
	for _, name := range []string{"buf.yaml", "buf.gen.yaml", "buf.lock"} {
		b, err := paths.ReadFile(name, repoRoot)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", errors.Wrapf(err, "read %s", name)
		}
		h := sha256.Sum256(b)
		lines = append(lines, name+":"+hex.EncodeToString(h[:]))
	}
	protos, err := findProtoFiles(repoRoot)
	if err != nil {
		return "", errors.Wrap(err, "scan proto files")
	}
	hashes, err := hashFiles(ctx, repoRoot, protos)
	if err != nil {
		return "", err
	}
	return strings.Join(append(lines, hashes...), "\n"), nil
}

// onlyChanged reports whether every input that differs between the input stamps prev
// and next is one of changed.
func onlyChanged(prev, next string, changed []string) bool {
	parse := func(stamp string) map[string]string {
		hashes := make(map[string]string)
		for line := range strings.SplitSeq(stamp, "\n") {
			if path, hash, ok := strings.CutLast(line, ":"); ok {
				hashes[path] = hash
			}
		}
		return hashes
	}
	prevHashes, nextHashes := parse(prev), parse(next)
	allowed := set.New[string]()
	for _, p := range changed {
		allowed.Add(filepath.ToSlash(p))
	}
	differs := func(a, b map[string]string) bool {
		for p, h := range a {
			if b[p] != h && !allowed.Contains(p) {
				return true
			}
		}
		return false
	}
	return !differs(prevHashes, nextHashes) && !differs(nextHashes, prevHashes)
}

// findProtoFiles walks repoRoot for .proto files, skipping common vendor / build / .git
// directories.
func findProtoFiles(repoRoot string) ([]string, error) {
	return walkExtensions(repoRoot, []string{".proto"}, nil)
}

// FindPbGoFiles returns the paths of the .pb.go and _grpc.pb.go outputs `buf generate`
// emits next to their .proto sources under repoRoot. It skips the same vendor, build,
// and .git directories findProtoFiles skips.
func FindPbGoFiles(repoRoot string) ([]string, error) {
	return walkExtensions(repoRoot, []string{".go"}, func(name string) bool {
		return strings.HasSuffix(name, ".pb.go") ||
			strings.HasSuffix(name, "_grpc.pb.go")
	})
}

func walkExtensions(
	repoRoot string,
	exts []string,
	namePred func(string) bool,
) ([]string, error) {
	skipDir := set.New(
		".git",
		"node_modules",
		"dist",
		"build",
		"target",
		"vendor",
		".oracle",
	)
	var out []string
	err := filepath.WalkDir(
		repoRoot,
		func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != repoRoot && skipDir.Contains(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(path)
			matchExt := slices.Contains(exts, ext)
			if !matchExt {
				return nil
			}
			if namePred != nil && !namePred(filepath.Base(path)) {
				return nil
			}
			out = append(out, path)
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FormatBufOutputs runs the configured formatter chain over every .pb.go and
// _grpc.pb.go file `buf generate` produced in the repo, writing back any whose
// canonical bytes differ. This restores the license header (and re-applies gofmt) to
// protoc's raw output, which otherwise lands on disk header-less.
//
// Returns the count of files actually rewritten. The walk is bounded by the same
// skip-list as findProtoFiles, so vendor / .oracle / build directories are not touched.
//
// Idempotent: re-running over already-canonical files is a no-op because the license
// formatter detects an existing header (any year) and returns the content unchanged,
// and gofmt is stable.
func FormatBufOutputs(
	ctx context.Context,
	repoRoot string,
	formatters *format.Registry,
	workers int,
) (int, error) {
	files, err := FindPbGoFiles(repoRoot)
	if err != nil {
		return 0, errors.Wrap(err, "scan .pb.go files")
	}
	if len(files) == 0 {
		return 0, nil
	}

	batch := make([]format.File, len(files))
	for i, path := range files {
		raw, err := paths.ReadFile(path, repoRoot)
		if err != nil {
			return 0, errors.Wrapf(err, "read %s", path)
		}
		batch[i] = format.File{Path: path, Content: raw}
	}

	formatted := formatters.FormatBatch(ctx, batch, workers)
	for _, f := range formatted {
		if f.Err != nil {
			return 0, errors.Wrap(f.Err, "format buf outputs")
		}
	}

	var written int
	for i, f := range formatted {
		if string(batch[i].Content) == string(f.Content) {
			continue
		}
		if err := os.WriteFile(files[i], f.Content, 0o644); err != nil {
			return written, errors.Wrapf(err, "write %s", files[i])
		}
		written++
	}
	return written, nil
}

// hashFiles sorts files and returns one "path:sha256" entry for each, with the path
// relative to repoRoot.
func hashFiles(ctx context.Context, repoRoot string, files []string) ([]string, error) {
	sort.Strings(files)
	hashes := make([]string, len(files))
	eg, gctx := errgroup.WithContext(ctx)
	eg.SetLimit(8)
	for i, p := range files {
		eg.Go(func() error {
			if err := gctx.Err(); err != nil {
				return err
			}
			b, err := paths.ReadFile(p, repoRoot)
			if err != nil {
				return errors.Wrapf(err, "read %s", p)
			}
			h := sha256.Sum256(b)
			rel, err := filepath.Rel(repoRoot, p)
			if err != nil {
				return err
			}
			hashes[i] = filepath.ToSlash(rel) + ":" + hex.EncodeToString(h[:])
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}
	return hashes, nil
}
