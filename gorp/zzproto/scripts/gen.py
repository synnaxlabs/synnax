# Usage: gen.py N v|p OUT [narrow]. Writes a package of N tables with value (v) or
# pointer (p) entries. "narrow" uses only a retrieve by key per table.
import os
import sys

n, mode, out = int(sys.argv[1]), sys.argv[2], sys.argv[3]
narrow = len(sys.argv) > 4 and sys.argv[4] == "narrow"
os.makedirs(out, exist_ok=True)
P = "*" if mode == "p" else ""
A = "&" if mode == "p" else ""
s = ['package x', '', 'import (', '\t"context"', '', '\t"github.com/synnaxlabs/gorp"',
     '\t"github.com/synnaxlabs/x/encoding/orc"', ')', '']
for i in range(n):
    s += f'''
type T{i} struct {{
	Key  [16]byte
	Name string
	N    int64
	F{i} int32
}}

func (t T{i}) GorpKey() [16]byte {{ return t.Key }}

func (t T{i}) EncodeOrc(w *orc.Writer) error {{
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}}

func (t *T{i}) DecodeOrc(r *orc.Reader) error {{
	var err error
	if _, err = r.Read(t.Key[:]); err != nil {{
		return err
	}}
	if t.Name, err = r.String(); err != nil {{
		return err
	}}
	t.N, err = r.Int64()
	return err
}}
'''.split("\n")
    if narrow:
        s += f'''
func Use{i}(ctx context.Context, db *gorp.DB) ({P}T{i}, error) {{
	var r {P}T{i}
	err := gorp.NewRetrieve[[16]byte, {P}T{i}]().Where(gorp.MatchKeys[[16]byte, {P}T{i}]([16]byte{{}})).Entry(&r).Exec(ctx, db)
	return r, err
}}
'''.split("\n")
        continue
    s += f'''
func Use{i}(ctx context.Context, db *gorp.DB) error {{
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, {P}T{i}]{{
		DB: db,
		Indexes: []gorp.Index[[16]byte, {P}T{i}]{{
			gorp.NewSortedIndex[[16]byte, {P}T{i}, string]("name", func(e *{P}T{i}) string {{ return (*e).Name }}),
		}},
	}})
	if err != nil {{
		return err
	}}
	es := []{P}T{i}{{{A}T{i}{{Name: "a"}}}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {{
		return err
	}}
	var r []{P}T{i}
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, {P}T{i}](func(_ gorp.Context, e *{P}T{i}) (bool, error) {{ return (*e).N > 0, nil }})).Entries(&r).Exec(ctx, db); err != nil {{
		return err
	}}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, {P}T{i}]([16]byte{{}})).ChangeErr(func(_ gorp.Context, e {P}T{i}) ({P}T{i}, error) {{ return e, nil }}).Exec(ctx, db); err != nil {{
		return err
	}}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, {P}T{i}]([16]byte{{}})).Exec(ctx, db); err != nil {{
		return err
	}}
	return t.Close()
}}
'''.split("\n")
open(os.path.join(out, "x.go"), "w").write("\n".join(s))
