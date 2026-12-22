"""Applies one mutant at a time to the tree and executes the suites that cover it."""
import subprocess, sys, pathlib, re
R = pathlib.Path(__file__).resolve().parent.parent
WL, ST, PR = "cesium/writer_log.go", "cesium/internal/state/writer.go", "cesium/internal/state/preload.go"
CW, CP = "cesium/writer.go", "cesium/writer_pause.go"
D = "core/pkg/distribution/framer/writer/"
SE, BR, SY = D + "session.go", D + "branch.go", D + "synchronizer.go"
CL = "func (w *logWriter) claimRoom("
RM = "func (s *State) room("
NX = "func (p *preloads) next("
LO = "func (s *session) leaveOut("
WF = "func (s *session) writeFitting("
M = [
 ("room-le", WL, CL, "last < w.room", "last <= w.room"),
 ("room-any-number", WL, CL, "w.number != 0 && last < w.room", "last < w.room"),
 ("room-never", WL, CL, "w.number != 0 && last < w.room", "false && last < w.room"),
 ("no-end-stretch", WL, CL, "if w.number != 0 {", "if false {"),
 ("refused-not-held", WL, CL, "w.in.held = true", "w.in.held = false"),
 ("room-not-kept", WL, CL, "w.room = room", "_ = room"),
 ("room-max", WL, CL, "w.room = room", "_ = room; w.room = telem.TimeStampMax"),
 ("start-not-lowered", WL, CL, "if w.idle || first < w.start {", "if w.idle {"),
 ("idle-kept", WL, CL, "if w.idle || first < w.start {", "if first < w.start {"),
 ("late-last-first", WL, CL, "taken.Last, err", "taken.First, err"),
 ("stamps-path", WL, "func (w *logWriter) claim(", " && w.stamps == nil {\n\t\treturn w.claimRoom", " {\n\t\treturn w.claimRoom"),
 ("order-breaks", WL, "func (w *logWriter) checkOrder(", "if !w.skipsLate {", "if true {"),
 ("r-pinned", ST, RM, "o.pinned || ", ""),
 ("r-idle", ST, RM, "o.idle || ", ""),
 ("r-bounded", ST, RM, "!o.bounded || ", ""),
 ("r-claim-reaches", ST, RM, "if o.reaches(first, last) {", "if false {"),
 ("r-claim-start", ST, RM, "room = min(room, o.start)", "_ = o.start"),
 ("r-last-le", ST, RM, "ch.last() < first", "ch.last() <= first"),
 ("r-next", ST, RM, "room = min(room, w.pre.next(ch, first, last))", "_ = ch"),
 ("r-no-claim", ST, "func (r *claimForRequest) run(", "s.claimFrom(r.w, r.first)", "s.claimFrom(r.w, r.last)"),
 ("n-later", PR, NX, "if l.Later && (!l.Neighbors", "if false && (!l.Neighbors"),
 ("n-upper", PR, NX, " || next.First > l.Upper", ""),
 ("n-no-nearest", PR, NX, "_, next = l.nearest(first, last, Pointer{}, next)", ""),
 ("w-prepare-fails", CW, "func (w *Writer) prepareGroups(", "w.failUnlessLate(err)", "w.fail(err)"),
 ("w-claim-fails", CW, "func (w *Writer) writeGroups(", "w.failUnlessLate(err)", "w.fail(err)"),
 ("pause-option", CP, "", "skipsLate:  w.skipsLate,", ""),
 ("s-one-half", SE, WF, "if n <= 1 {", "if n <= 2 {"),
 ("s-refused-lost", SE, WF, "refused || restRefused, err", "restRefused, err"),
 ("s-rest-refused-lost", SE, WF, "refused || restRefused, err", "refused, err"),
 ("s-wait", SE, WF, "return out, refused, s.waitStamps(ctx, w, in, out)", "return out, refused, nil"),
 ("s-lacked-named", SE, LO, "if lacked && len(keys) == 0 {", "if false {"),
 ("s-lacked-lost", SE, LO, "late.Stamp, late.Last = err.Stamp, err.Last\n\treturn lacked", "late.Stamp, late.Last = err.Stamp, err.Last\n\treturn false"),
 ("s-clock-named", SE, LO, "} else if key != err.Clock {", "} else {"),
 ("s-count", SE, LO, "late.Samples++", "late.Samples = 1"),
 ("s-newest", SE, LO, "late.Stamp, late.Last = err.Stamp, err.Last", "if late.Stamp == 0 { late.Stamp, late.Last = err.Stamp, err.Last }"),
 ("b-late-kept", BR, "", "b.late = nil\n", ""),
 ("b-late-silent", BR, "", " && len(late) == 0 &&", " &&"),
 ("y-late-lost", SY, "", "if ok && len(res.Late) > 0 {", "if false {"),
]
def sh(cwd, *a):
    p = subprocess.run(a, cwd=R / cwd, capture_output=True, text=True, timeout=1500)
    return p.returncode, re.sub(r"S{20,}", "", p.stdout + p.stderr)
G = ["go", "tool", "ginkgo", "--timeout=20m"]
STEPS = [
 ("state", "cesium", G + ["--focus", "ClaimFor", "./internal/state"]),
 ("cesium", "cesium", G + ["--focus", "skips late samples", "."]),
 ("framer", "core", G + ["--skip", "against a model", "./pkg/distribution/framer/writer"]),
 ("arc", "core", G + ["--focus", "refuses for their time", "./pkg/service/arc/task"]),
 ("model", "core", G + ["--focus", "against a model", "./pkg/distribution/framer/writer"]),
]
names = sys.argv[1:]
print("LISTED", len(M), flush=True)
for name, c, a in STEPS if not names or "base" in names else []:
    code, out = sh(c, *a)
    print("BASE", name, code, "" if code == 0 else out[-3000:], flush=True)
for name, f, anchor, old, new in M:
    if names and name not in names: continue
    p = R / f; src = p.read_text()
    at = src.index(anchor) if anchor else 0
    i = src.find(old, at)
    end = src.find("\n}\n", at) if anchor else len(src)
    if i < 0 or i > end:
        print("NOPLACE", name, flush=True); continue
    p.write_text(src[:i] + new + src[i + len(old):])
    try:
        res = []
        for step, c, a in STEPS:
            if f.startswith("core/") and step in ("state", "cesium"): continue
            try: code, out = sh(c, *a)
            except subprocess.TimeoutExpired: code, out = 99, "timeout"
            if "Failed to compile" in out or "[build failed]" in out:
                res.append("NOCOMPILE " + " ".join(re.findall(r"\S+\.go:\d+:\d+: .*", out)[:2])); break
            res.append(step + ("=green" if code == 0 else "=RED"))
            if code != 0 and step != "model": break
        print("SURVIVED" if all("green" in r for r in res) else "killed", name, *res, flush=True)
    finally: p.write_text(src)
