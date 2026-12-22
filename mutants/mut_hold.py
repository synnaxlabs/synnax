import pathlib, re, subprocess
F = pathlib.Path("core/pkg/service/sift/ingest/reader.go"); SRC = F.read_text()
OLD, NEW = "if err != nil || !stored {", "if err != nil || (!stored && ctx == nil) {"
assert SRC.count(OLD) == 1
def go(name, *args):
    p = subprocess.run(["go", "tool", "ginkgo", "--no-color", *args, "./pkg/service/sift/ingest"], cwd="core", capture_output=True, text=True)
    print(name, p.returncode, re.findall(r"^Ran .*|\[FAIL\].*|\S+\.go:\d+:\d+: .*", p.stdout + p.stderr, re.M)[:10], flush=True)
ONE = "--focus=Should hold a live sample until storage holds"
for n in range(3): go("spec", ONE)
F.write_text(SRC.replace(OLD, NEW)); go("hold-none, my spec", ONE)
go("hold-none, the specs of main", "--skip=Should hold a live sample until storage holds"); F.write_text(SRC)
