// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package git

import (
	"context"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// MaxObjectSize is the most bytes that a Writer stores in one object. The codec of Gorp
// reads back no longer field, but writes one with no error.
const MaxObjectSize = 10_000_000

// store is the object store that go-git reads and writes in one transaction or
// snapshot.
type store struct {
	ctx context.Context
	tables
	snap gorp.Snapshot
	// tx is nil in a store that only reads.
	tx gorp.Tx
}

var (
	_ storer.EncodedObjectStorer = store{}

	errUnsupported = errors.New("the repository does not support this operation")
)

// NewEncodedObject implements storer.EncodedObjectStorer.
func (s store) NewEncodedObject() plumbing.EncodedObject {
	return new(plumbing.MemoryObject)
}

// SetEncodedObject implements storer.EncodedObjectStorer.
func (s store) SetEncodedObject(o plumbing.EncodedObject) (plumbing.Hash, error) {
	hash := o.Hash()
	if s.tx == nil {
		return plumbing.ZeroHash, errUnsupported
	}
	if o.Size() > MaxObjectSize {
		return plumbing.ZeroHash, validate.Errorf(
			"%d bytes is over the limit of 10 MB", o.Size(),
		)
	}
	if err := s.HasEncodedObject(hash); err == nil {
		return hash, nil
	} else if !errors.Is(err, plumbing.ErrObjectNotFound) {
		return plumbing.ZeroHash, err
	}
	content, err := read(o)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err = s.objects.NewCreate().Entry(&Object{
		Hash:    hash.String(),
		Type:    ObjectType(o.Type().String()),
		Content: content,
	}).Exec(s.ctx, s.tx); err != nil {
		return plumbing.ZeroHash, err
	}
	return hash, nil
}

// EncodedObject implements storer.EncodedObjectStorer.
func (s store) EncodedObject(
	t plumbing.ObjectType,
	hash plumbing.Hash,
) (plumbing.EncodedObject, error) {
	var stored Object
	entry := &stored
	if err := s.objects.NewRetrieve().
		Where(gorp.MatchKeys[Hash, *Object](hash.String())).
		Entry(&entry).
		Exec(s.ctx, s.snap); errors.Is(err, query.ErrNotFound) {
		return nil, plumbing.ErrObjectNotFound
	} else if err != nil {
		return nil, err
	}
	storedType, err := plumbing.ParseObjectType(string(entry.Type))
	if err != nil {
		return nil, err
	}
	if t != plumbing.AnyObject && t != storedType {
		return nil, plumbing.ErrObjectNotFound
	}
	o := new(plumbing.MemoryObject)
	o.SetType(storedType)
	if _, err = o.Write(entry.Content); err != nil {
		return nil, err
	}
	return o, nil
}

// HasEncodedObject implements storer.EncodedObjectStorer.
func (s store) HasEncodedObject(hash plumbing.Hash) error {
	exists, err := s.objects.NewRetrieve().
		Where(gorp.MatchKeys[Hash, *Object](hash.String())).
		Exists(s.ctx, s.snap)
	if err == nil && !exists {
		return plumbing.ErrObjectNotFound
	}
	return err
}

// EncodedObjectSize implements storer.EncodedObjectStorer.
func (s store) EncodedObjectSize(hash plumbing.Hash) (int64, error) {
	o, err := s.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return 0, err
	}
	return o.Size(), nil
}

// IterEncodedObjects implements storer.EncodedObjectStorer. It always fails, because
// only maintenance commands of go-git list every object.
func (s store) IterEncodedObjects(
	plumbing.ObjectType,
) (storer.EncodedObjectIter, error) {
	return nil, errUnsupported
}

// AddAlternate implements storer.EncodedObjectStorer. It always fails, because the
// repository borrows no objects from another one.
func (s store) AddAlternate(string) error { return errUnsupported }

func read(o plumbing.EncodedObject) ([]byte, error) {
	r, err := o.Reader()
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(r)
	if err = errors.Combine(err, r.Close()); err != nil {
		return nil, err
	}
	return content, nil
}
