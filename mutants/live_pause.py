# Breaks of the pause rule. Each must turn red in a spec that is named here.
import subprocess
J = "../arc/go/join/automatic.go"
T = "pkg/service/framer/calculation/transform.go"
BREAKS = [
    ("as it is", J, "", ""),
    ("no pause", J, "in.quiet += now - last", "in.quiet += 0"),
    ("moves at each push", J, "in.pushed && in.quiet == in.arrived &&", "in.pushed &&"),
    ("a stopped input starts again", J, "last < in.stopsAt() && j.fast(k)", "j.fast(k)"),
    ("one quiet input is enough", J, "		if now < in.stopsAt() {\n			return\n", "		if now < in.stopsAt() && k == i {\n			return\n"),
    ("a slow input ends a pause", J, "	if !j.fast(i) {\n		return\n	}\n	last", "	last"),
    ("a stamp twice", J, "				j.emitHeld(j.number(lead.place), stamp, out)\n", "				j.emitHeld(j.number(lead.place), stamp, out)\n				j.emitHeld(j.last+1, stamp, out)\n"),
    ("stops at once", J, "telem.TimeStamp(limit) + 1", "telem.TimeStamp(limit*0) + 1"),
    ("the timer goes before a frame", T, "				case req, ok = <-g.In.Outlet():\n				default:\n", "				default:\n"),
]
SPECS = [
    ("model and vectors", "../arc/go", ["./join"], ""),
    ("the pause in the Core", ".", ["./pkg/service/framer"], "Should.equal.history.across.a.pause"),
    ("the busy calculation", ".", ["./pkg/service/framer/calculation"], "Should.not.count.an.input.as.stopped"),
]
def sh(*a, cwd="."):
    r = subprocess.run(a, cwd=cwd, capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr
print(sh("git", "rev-parse", "HEAD")[1].strip(), flush=True)
for name, path, old, new in BREAKS:
    src = open(path).read()
    if old:
        assert src.count(old) == 1, (name, src.count(old))
        open(path, "w").write(src.replace(old, new))
    for spec, cwd, pkg, focus in SPECS:
        cmd = ["go", "tool", "ginkgo", "-v", "--no-color", "--timeout", "15m"]
        rc, out = sh(*cmd, *(["--focus=" + focus] if focus else []), *pkg, cwd=cwd)
        ran = [l for l in out.splitlines() if l.startswith("Ran ")]
        fails = sorted({l.strip()[:190] for l in out.splitlines() if l.strip().startswith("[FAIL]")})
        state = "NOT EXECUTED" if not ran else ("green" if rc == 0 else "RED")
        print(f"BREAK {name} | {spec}: {state} {ran} ", flush=True)
        for l in fails[:12]:
            print("   ", l, flush=True)
        if not ran:
            print(out[-1200:], flush=True)
        if not old:
            for l in out.splitlines():
                if l.strip().startswith("CUT") or "CUT \"" in l:
                    print("   ", l[l.index("CUT"):][:200], flush=True)
    open(path, "w").write(src)
print(sh("git", "status", "--short")[1])
