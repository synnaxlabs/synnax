import json, os, sys
M = os.getcwd(); D = sys.argv[1]
S, W = "internal/state/writer.go", "internal/write/group.go"
F = [
 ("since-last", W, "w.number, w.next, w.since = kept.Number, kept.Next, kept.Last+1\n", "", '\t\t\tif broken("since-last") {\n\t\t\t\tw.since = kept.Last\n\t\t\t}\n\t\t\tif broken("next-zero") {\n\t\t\t\tw.next = 0\n\t\t\t}\n\t\t\tif broken("next-skips") {\n\t\t\t\tw.next++\n\t\t\t}\n'),
 ("step-lost", W, "\tw.last, w.step, w.known = kept.Last, kept.Step, true\n", "", '\tif broken("step-lost") {\n\t\tw.step = 0\n\t}\n\tif broken("step-double") {\n\t\tw.step *= 2\n\t}\n'),
 ("number-even", W, "\tw.number, err = w.st.NewAlignment()\n", "", '\tif broken("number-even") {\n\t\tw.number = max(w.number&^1, 1)\n\t}\n'),
 ("history-less", W, "\tfor _, b := range backfills {\n", "", '\t\tif broken("history-less") && len(w.keys) > 1 && b.Key == w.keys[len(w.keys)-1].ch.Key {\n\t\t\tcontinue\n\t\t}\n'),
 ("fresh-stays", W, "\tgoesOn := w.fresh && w.started\n\tw.fresh = false\n", "", '\tif broken("fresh-stays") {\n\t\tw.fresh = true\n\t}\n'),
 ("end-does-nothing", W, "\tw.writeSkipped = false\n\tif _, skipped, err := w.commit(ctx, skip)", '\tif broken("end-does-nothing") {\n\t\treturn false, nil\n\t}\n', ""),
 ("free-no-claims", S, "\t\tfor _, o := range ch.claims {\n\t\t\tif o.w != w && !o.pinned && o.reaches(first, last) {\n", "", '\t\t\t\tif broken("free-no-claims") {\n\t\t\t\t\tcontinue\n\t\t\t\t}\n'),
 ("free-no-stored", S, "\t\tif _, ok := w.pre.overlaps(ch, first, last); ok {\n", "", '\t\t\tif broken("free-no-stored") {\n\t\t\t\tcontinue\n\t\t\t}\n'),
 ("gap-of-clock-only", S, "\t\tfor _, c := range w.claims {\n\t\t\tc.start = min(c.start, gap)\n", None, None),
 ("takes-any-end", S, "\treturn !ok || p.Last < at\n", '\tif broken("takes-any-end") {\n\t\treturn true\n\t}\n', ""),
 ("takes-over-gap", S, "\tp, ok := seg.Pointers.Last()\n\tif !ok {\n\t\treturn false\n\t}\n\ti := after(", '\tif broken("takes-over-gap") {\n\t\treturn false\n\t}\n', ""),
 ("kept-on-sealed", S, "\treturn ok && endsAt(seg.vis, telem.NewAlignment(s.Number, s.Next))\n", '\tif broken("kept-on-sealed") {\n\t\treturn ok\n\t}\n\tif broken("extends-off") {\n\t\treturn ok && endsAt(seg.vis, telem.NewAlignment(s.Number, s.Next+1))\n\t}\n', ""),
]
ids, text = [], {}
for i, f, a, before, after in F:
    s = text.get(f) or open(f).read()
    assert s.count(a) == 1, (i, s.count(a))
    if i == "gap-of-clock-only":
        new = '\t\tfor k, c := range w.claims {\n\t\t\tif broken("gap-of-clock-only") && k != w.cfg.Clock {\n\t\t\t\tcontinue\n\t\t\t}\n\t\t\tc.start = min(c.start, gap)\n'
    else:
        new = before + a + after
    ids += [x.split('"')[0] for x in new.split('broken("')[1:]]
    text[f] = s.replace(a, new)
rep = {}
for f, s in text.items():
    n = D + "/" + f.replace("/", "_"); open(n, "w").write(s); rep[M + "/" + f] = n
    p = os.path.basename(os.path.dirname(f)); h = D + "/h_" + p + ".go"
    open(h, "w").write('package %s\n\nimport "os"\n\nfunc broken(id string) bool { return os.Getenv("BREAK") == id }\n' % p)
    rep[M + "/" + os.path.dirname(f) + "/zz_broken.go"] = h
json.dump({"Replace": rep}, open(D + "/new.json", "w"))
for n in ("session_append_check", "stretch_check", "stretch_segment_check", "stretch_step_check", "writer_stretch"):
    rep[M + "/" + n + "_test.go"] = M + "/testdata/zzstr/old/" + n + "_test.go"
json.dump({"Replace": rep}, open(D + "/old.json", "w"))
print(" ".join(dict.fromkeys(ids)))
