// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"encoding/json/v2"
	"reflect"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Keep reports whether a check of a config goes on past err, an error at a path of the
// config, instead of returning it. A nil Keep goes on past no error.
type Keep = func(err error) bool

// Ratchet returns the Keep for the checks of e, an entry that replaces stored. It runs
// check on stored with a Keep that notes the path of each validation error and the
// value at that path, and goes on. The Keep it returns goes on past a validation error
// of e when stored had an error at the same path and the value at that path did not
// change, so a save keeps a break that stored already had and refuses a new one. A path
// names an element of a list by its key, field, or message, and else by its index, so a
// path holds when an edit moves the element. The Keep reads e at its first call.
// Ratchet returns a nil Keep when stored is nil, and the error of check that is not a
// validation error. A validation error that check returns notes no more paths.
func Ratchet[E any](stored, e *E, check func(e *E, keep Keep) error) (Keep, error) {
	if stored == nil {
		return nil, nil
	}
	storedTree, err := treeOf(stored)
	if err != nil {
		return nil, err
	}
	broken := make(map[string]any)
	if err = check(stored, func(err error) bool {
		if !errors.Is(err, validate.ErrValidation) {
			return false
		}
		for _, p := range pathsOf(err) {
			id, value := locate(storedTree, p)
			broken[id] = value
		}
		return true
	}); err != nil && !errors.Is(err, validate.ErrValidation) {
		return nil, err
	}
	var tree any
	return func(err error) bool {
		if !errors.Is(err, validate.ErrValidation) {
			return false
		}
		if tree == nil {
			var treeErr error
			if tree, treeErr = treeOf(e); treeErr != nil {
				return false
			}
		}
		paths := pathsOf(err)
		for _, p := range paths {
			id, value := locate(tree, p)
			was, ok := broken[id]
			if !ok || !reflect.DeepEqual(was, value) {
				return false
			}
		}
		return len(paths) > 0
	}, nil
}

// treeOf returns e as the JSON values that a path of e names.
func treeOf[E any](e *E) (any, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, errors.Wrapf(validate.ErrValidation, "encoding config: %s", err)
	}
	var tree any
	if err = json.Unmarshal(b, &tree); err != nil {
		return nil, errors.Wrapf(validate.ErrValidation, "decoding config: %s", err)
	}
	return tree, nil
}

// pathsOf returns the path of each member of err, or nil when a member has no path.
func pathsOf(err error) [][]string {
	members := errors.UnwrapMulti(err)
	if members == nil {
		members = []error{err}
	}
	paths := make([][]string, 0, len(members))
	for _, m := range members {
		p, ok := errors.AsType[validate.PathError](m)
		if !ok {
			return nil
		}
		paths = append(paths, p.Path)
	}
	return paths
}

// identities are the members that name an element of a list, in order of preference.
var identities = [...]string{"key", "field", "message"}

// locate returns the identity of path in tree, which names each element of a list by
// its identity, and the value at path, or nil when tree holds none. A segment that
// names an element of a list holds its index or its identity.
func locate(tree any, path []string) (string, any) {
	id := make([]string, len(path))
	node := tree
	for i, seg := range path {
		id[i] = seg
		switch n := node.(type) {
		case map[string]any:
			node = n[seg]
		case []any:
			node = nil
			if j, err := strconv.Atoi(seg); err == nil && j >= 0 && j < len(n) {
				node = n[j]
				if name := identityOf(node); name != "" {
					id[i] = name
				} else {
					id[i] = "#" + seg
				}
				continue
			}
			for _, el := range n {
				if identityOf(el) == seg {
					node = el
					break
				}
			}
		default:
			node = nil
		}
	}
	return strings.Join(id, "."), node
}

// identityOf returns the first of identities that el holds as a non-empty string, or ""
// when el holds none.
func identityOf(el any) string {
	m, ok := el.(map[string]any)
	if !ok {
		return ""
	}
	for _, name := range identities {
		if s, ok := m[name].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
