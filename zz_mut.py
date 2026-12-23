#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# mut.py N FILE: break number N of emitAlone.
import sys

n, p = int(sys.argv[1]), sys.argv[2]
t = open(p).read()
i = t.index("func (j *Join) emitAlone(")
j = t.index("\n}\n", i)
f = t[i:j]
M = [
    (
        "end one too far",
        "end = min(end, in.stamps[in.first]-1)",
        "end = min(end, in.stamps[in.first])",
    ),
    ("no end at the other input", "end = min(end, in.stamps[in.first]-1)", "_ = in"),
    (
        "one sample less in the values and stamps",
        "if n = even(lead.alignments[lead.first : lead.first+n]); n < 2 {",
        "if n = even(lead.alignments[lead.first : lead.first+n])-1; n < 2 {",
    ),
    (
        "alignments not even",
        "n = even(lead.alignments[lead.first : lead.first+n])",
        "_ = n",
    ),
    (
        "step always 1",
        "step := lead.alignments[lead.first] - lead.alignments[lead.first-1]",
        "step := telem.Alignment(1)",
    ),
    ("step not checked when not whole", "!j.whole && step != 1", "false"),
    ("no guard at the last index", "> math.MaxUint32", "> math.MaxUint32<<8"),
    (
        "held alignment stays",
        "j.auto.inputs[place].held.alignment = lead.alignments[from+n-1]",
        "_ = place",
    ),
    (
        "time range ends at the first",
        "run.Time.TimeRange.End = after(stamps[n-1])",
        "run.Time.TimeRange.End = after(stamps[0])",
    ),
    (
        "last number wrong",
        "j.last, j.joined = number+telem.Alignment(n-1)*step, true",
        "j.last, j.joined = number, true",
    ),
    ("one held value less", "for range n {", "for range n - 1 {"),
    (
        "counted other inputs",
        "len(counted) != 1 || counted[0] != place || ",
        "_ = counted, ",
    ),
    ("count not returned", "	return n", "	return 0"),
]
if n >= len(M):
    sys.exit(9)
name, o, w = M[n]
if name == "counted other inputs":
    w = "len(counted) > 9 || "
assert f.count(o) >= 1, name
k = f.rindex(o) if name == "count not returned" else f.index(o)
f = f[:k] + w + f[k + len(o) :]
open(p, "w").write(t[:i] + f + t[j:])
print(n, name)
