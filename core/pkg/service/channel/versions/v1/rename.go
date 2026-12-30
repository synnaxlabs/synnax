// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
)

// renamePrefix starts the key of each staged rename. The rest of the key is the
// resource ID, and the value is the reason of the first rename in one byte, then the
// name before it.
const renamePrefix = "sy_v63_staged_rename/"

// Reason is why the upgrade renamed a resource.
type Reason uint8

const (
	// ReasonInvalidBytes is a name that held bytes that are not valid UTF-8.
	ReasonInvalidBytes Reason = iota + 1
	// ReasonSeparator is a name that held a '.', which separates the folders of a path.
	ReasonSeparator
	// ReasonEmpty is an empty name, or a channel name of only whitespace.
	ReasonEmpty
	// ReasonRepeat is a name that another resource of the same kind beside it held.
	ReasonRepeat
	// ReasonClash is a name that a resource of the other kind beside it held: a channel
	// beside a folder, or a folder beside a channel.
	ReasonClash
	// ReasonMetricsFolder is the name of the metrics folder on a top-level channel. The
	// Core keeps that top-level name for its metrics folder.
	ReasonMetricsFolder
	// ReasonModule is the name of a top-level folder that holds a channel named like a
	// member of the module of that name, which a stored Arc reads. A path through the
	// folder would also name the member.
	ReasonModule
	// ReasonOuterSpace is a channel name that started or ended with whitespace.
	ReasonOuterSpace
)

// renameReason returns why a name pass renames a resource that holds name: what in name
// a path cannot hold, or else ReasonRepeat.
func renameReason(name string) Reason {
	switch {
	case !utf8.ValidString(name):
		return ReasonInvalidBytes
	case strings.ContainsRune(name, '.'):
		return ReasonSeparator
	case name == "":
		return ReasonEmpty
	}
	return ReasonRepeat
}

// channelRenameReason returns why the name pass renames a channel that holds name: what
// in name a channel cannot hold, or else ReasonRepeat.
func channelRenameReason(name string) Reason {
	reason := renameReason(name)
	switch {
	case reason != ReasonRepeat || !hasOuterSpace(name):
		return reason
	case strings.TrimSpace(name) == "":
		return ReasonEmpty
	}
	return ReasonOuterSpace
}

// StagedRename is a stored resource that the upgrade renamed.
type StagedRename struct {
	// ID is the renamed resource.
	ID resource.ID
	// From is the name that the resource held before the upgrade.
	From string
	// Reason is why the upgrade first renamed the resource.
	Reason Reason
}

func renameKey(id resource.ID) []byte { return []byte(renamePrefix + id.String()) }

// StageRename records that the upgrade renamed the resource id from the name from, for
// reason. A later rename of id keeps the first from and reason.
func StageRename(
	ctx context.Context,
	tx kv.ReadWriter,
	id resource.ID,
	from string,
	reason Reason,
) error {
	key := renameKey(id)
	_, closer, err := tx.Get(key)
	if err == nil {
		return closer.Close()
	}
	if !errors.Is(err, query.ErrNotFound) {
		return err
	}
	return tx.Set(ctx, key, append([]byte{byte(reason)}, from...))
}

// StagedRenames returns each rename that StageRename recorded, in the order of their
// resource IDs.
func StagedRenames(r kv.Reader) (renames []StagedRename, err error) {
	iter, err := r.OpenIterator(kv.IterPrefix([]byte(renamePrefix)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	for iter.First(); iter.Valid(); iter.Next() {
		id := string(bytes.TrimPrefix(iter.Key(), []byte(renamePrefix)))
		typ, key, ok := strings.Cut(id, ":")
		if !ok {
			return nil, errors.Newf("staged rename has no resource ID: %q", id)
		}
		value := iter.Value()
		if len(value) == 0 {
			return nil, errors.Newf("staged rename of %s has no reason", id)
		}
		renames = append(renames, StagedRename{
			ID:     resource.ID{Type: resource.Type(typ), Key: key},
			From:   string(value[1:]),
			Reason: Reason(value[0]),
		})
	}
	return renames, iter.Error()
}

// ClearRenames deletes every staged rename.
func ClearRenames(ctx context.Context, tx kv.ReadWriter) error {
	renames, err := StagedRenames(tx)
	if err != nil {
		return err
	}
	for _, r := range renames {
		if err = tx.Delete(ctx, renameKey(r.ID)); err != nil {
			return err
		}
	}
	return nil
}

// UnstageRename deletes the staged rename of id, for a resource that the upgrade
// deletes. It does nothing when id has none.
func UnstageRename(ctx context.Context, tx kv.Writer, id resource.ID) error {
	return tx.Delete(ctx, renameKey(id))
}

// FreeName returns base when taken reports false for it, and else base with the first
// suffix (_2, _3) for which taken reports false.
func FreeName(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		if name := base + "_" + strconv.Itoa(i); !taken(name) {
			return name
		}
	}
}
