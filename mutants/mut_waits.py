import re, subprocess, sys, pathlib
F = pathlib.Path("cesium/internal/state/writer.go"); SRC = F.read_text()
def mut(fn, nth, recv):
    a = SRC.index(") %s(" % fn); e = SRC.index("\n}\n", a); body = SRC[a:e]
    pat = recv + ".startAfter(key)"; at = [m.start() for m in re.finditer(re.escape(pat), body)]
    i = a + at[nth]; return SRC[:i] + recv + ".cfg.Start" + SRC[i + len(pat):]
M = {"handTo-check": ("handTo", 0, "to"), "moveTo-check": ("moveTo", 0, "to"),
     "moveTo-takeover": ("moveTo", 1, "to"), "claimFree-check": ("claimFree", 0, "w")}
def go():
    p = subprocess.run(["go", "tool", "ginkgo", "--no-color", "--focus", "Check: a claim that starts after the stored data", "./internal/state"], cwd="cesium", capture_output=True, text=True)
    out = p.stdout + p.stderr
    return p.returncode, re.findall(r"^Ran .*|\[FAIL\].*|\S+\.go:\d+:\d+: .*|^.*Expected.*|.*deadline.*", out, re.M)[:12]
print("BASE", *go(), flush=True)
for n, a in M.items():
    F.write_text(mut(*a)); c, o = go(); print("killed" if c else "SURVIVED", n, o, flush=True); F.write_text(SRC)
