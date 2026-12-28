import json, os, sys
M, D = sys.argv[1] + "/cesium/internal/state", sys.argv[2]
F = [
 ("view.go", "\treturn s.dur.created && s.vis.Length == s.dur.length\n", 'at-no-create', '\tif broken("at-no-create") {\n\t\treturn s.vis.Length == s.dur.length\n\t}\n\tif broken("at-no-length") {\n\t\treturn s.dur.created\n\t}\n\tif broken("at-never") {\n\t\treturn false\n\t}\n'),
 ("view.go", "\ts.seal = sealLogged\n", 'log-marks-not', '\tif broken("log-marks-not") {\n\t\ts.seal = sealOfWriter\n\t\treturn log.Seal{Segment: s.vis.ID, Length: s.vis.Length, TailCRC: s.vis.TailCRC}\n\t}\n\tif broken("log-keeps-held") {\n\t\treturn log.Seal{Segment: s.vis.ID, Length: s.vis.Length, TailCRC: s.vis.TailCRC}\n\t}\n'),
 ("writer.go", "\t\t\t\tseg.seal = sealHeld\n", 'refused-not-held', '\t\t\t\tif broken("refused-not-held") {\n\t\t\t\t\tcontinue\n\t\t\t\t}\n\t\t\t\tif broken("second-refusal-lost") && seg.seal == sealLogged {\n\t\t\t\t\tcontinue\n\t\t\t\t}\n'),
 ("writer.go", "\tseg.sealRetried = true\n", 'retry-forever', '\tif broken("retry-forever") {\n\t\tdefer func() { seg.sealRetried = false }()\n\t}\n\tif broken("retry-never") {\n\t\treturn\n\t}\n'),
 ("writer.go", "\t\tcase seg.seal == sealOfWriter:\n", 'take-back-logged', None),
 ("writer.go", "\t\t\ts.retrySeal(seg)\n\t\tcase", 'take-back-no-retry', None),
 ("writer.go", "\tif !seg.unused() || seg.sealRetried || s.core.intents.Contains(seg.key) {\n", 'retry-used', None),
 ("replace.go", "\tch.tag(old, 0)\n\tch.kill(", 'tag-stays', None),
 ("writer.go", "\t\t\tif seg.atDurable() {\n\t\t\t\tseals = append(seals, seg.logSeal())\n", 'switch-any', None),
 ("owner.go", "(seg.vis.Sealed && seg.seal != sealHeld) || !seg.atDurable() ||", 'delete-any', None),
 ("writer.go", "\tch.publish()\n\treturn seg.logSeal()\n", 'unheld-of-writer', None),
]
N = {
 'take-back-no-retry': '\t\t\tif !broken("take-back-no-retry") {\n\t\t\t\ts.retrySeal(seg)\n\t\t\t}\n\t\tcase',
 'retry-used': '\tif (!seg.unused() && !broken("retry-used")) || seg.sealRetried || (s.core.intents.Contains(seg.key) && !broken("retry-intent")) {\n',
 'tag-stays': '\tif !broken("tag-stays") {\n\t\tch.tag(old, 0)\n\t}\n\tch.kill(',
 'take-back-logged': '\t\tcase broken("take-back-none"):\n\t\tcase seg.seal == sealOfWriter || (broken("take-back-logged") && seg.seal == sealLogged):\n',
 'switch-any': '\t\t\tif seg.atDurable() || broken("switch-any") {\n\t\t\t\tif broken("switch-skips") {\n\t\t\t\t\tcontinue\n\t\t\t\t}\n\t\t\t\tseals = append(seals, seg.logSeal())\n',
 'delete-any': '(seg.vis.Sealed && seg.seal != sealHeld) || (!seg.atDurable() && !broken("delete-any")) || (broken("delete-skips-held") && seg.seal == sealHeld) ||',
 'unheld-of-writer': '\tch.publish()\n\tif broken("unheld-of-writer") {\n\t\treturn log.Seal{Segment: seg.vis.ID, Length: seg.vis.Length, TailCRC: seg.vis.TailCRC}\n\t}\n\treturn seg.logSeal()\n',
}
ids, text = [], {}
for f, a, i, before, *mid in F:
    s = text.get(f) or open(M + "/" + f).read()
    assert s.count(a) == 1, (i, s.count(a))
    if i in N: new = N[i]
    elif mid: k = a.index("\n") + 1; new = a[:k] + before + a[k:]
    else: new = before + a
    ids += [x.split('"')[0] for x in new.split('broken("')[1:]]
    text[f] = s.replace(a, new)
rep = {}
for f, s in text.items():
    open(D + "/" + f, "w").write(s); rep[M + "/" + f] = D + "/" + f
open(D + "/zz_broken.go", "w").write('package state\n\nimport "os"\n\nfunc broken(id string) bool { return os.Getenv("BREAK") == id }\n')
rep[M + "/zz_broken.go"] = D + "/zz_broken.go"
rep[M + "/zz_state_seal_test.go"] = D + "/zz_state_seal_test.go"
json.dump({"Replace": rep}, open(D + "/brk.json", "w")); print(" ".join(dict.fromkeys(ids)))
