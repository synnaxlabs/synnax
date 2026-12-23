#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import sys

n, p = int(sys.argv[1]), sys.argv[2]
t = open(p).read()
i = t.index("func (j *Join) emitLed(")
j = t.index("// countedChanges reports", i)
f = t[i:j]
M = [
    (
        "block one sample past the end",
        "return stamps[k] > end })",
        "return k > 0 && stamps[k-1] > end })",
    ),
    (
        "one sample less than it says",
        "	stamps = stamps[:n]\n",
        "	stamps = stamps[:n-1]\n",
    ),
    (
        "alignments not even",
        "n = even(lead.alignments[first : first+n])",
        "_ = even(lead.alignments[first : first+n])",
    ),
    (
        "stamps of the same clock not compared",
        "n = prefix(in.stamps[in.first:min(in.first+n, len(in.stamps))], stamps)",
        "n = min(n, len(in.stamps)-in.first)",
    ),
    (
        "alignments of the same clock not compared",
        "n = prefix(in.alignments[in.first:in.first+n], lead.alignments[first:])",
        "_ = 0",
    ),
    (
        "step always 1",
        "step := lead.alignments[first+1] - lead.alignments[first]",
        "step := telem.Alignment(1)",
    ),
    ("step not checked when not whole", "!j.whole && step != 1", "false"),
    ("no guard at the last index", "> math.MaxUint32", "> math.MaxUint32<<8"),
    ("time range ends at the first", "after(stamps[n-1])", "after(stamps[0])"),
    (
        "last number wrong",
        "j.last, j.joined = number+telem.Alignment(n-1)*step, true",
        "j.last, j.joined = number, true",
    ),
    (
        "other input one stamp late",
        "if k < len(in.stamps) && in.stamps[k] <= stamp {",
        "if k < len(in.stamps) && in.stamps[k] < stamp {",
    ),
    (
        "other input moves one sample only",
        "for k < len(in.stamps) && in.stamps[k] <= stamp {",
        "if k < len(in.stamps) && in.stamps[k] <= stamp {",
    ),
    (
        "pass to the first stamp only",
        "	j.passSettled(stamps[n-1])\n",
        "	j.passSettled(stamps[0])\n",
    ),
    (
        "held value stays",
        "			held = in.data[(k-1)*in.density : k*in.density]\n",
        "",
    ),
]
if n >= len(M):
    sys.exit(9)
name, o, w = M[n]
assert f.count(o) == 1, (name, f.count(o))
open(p, "w").write(t[:i] + f.replace(o, w) + t[j:])
print(n, name)
