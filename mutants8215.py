import subprocess, sys
J = "arc/go/join/join.go"; N = "arc/go/stl/join/join.go"; P = "core/pkg/service/calculation/primary.go"
M = [
 ("load_skips_repeat", J, "stamp == last && j.live && !load", "stamp == last && j.live"),
 ("history_skips_repeat", J, "stamp == last && j.live && !load", "stamp == last && !load"),
 ("live_push_keeps_repeat", J, "stamp < last || stamp == last && j.live && !load", "stamp < last"),
 ("fall_kept", J, "(stamp < last || stamp == last && j.live && !load)", "(stamp == last && j.live && !load)"),
 ("before_push_as_push", J, "\tj.add(i, data, t, true)\n\tn, _ :=", "\tj.add(i, data, t, false)\n\tn, _ :="),
 ("aligned_primary_only", J, "aligned := i == j.primary || !j.live", "aligned := i == j.primary || j.live"),
 ("shared_ignores_own_repeat", J, "!repeats(next, d) && !repeats(stamps, d)", "!repeats(stamps, d)"),
 ("shared_ignores_primary_repeat", J, "!repeats(next, d) && !repeats(stamps, d)", "!repeats(next, d)"),
 ("shared_cut_stamps", J, "m = j.sharedFor(in, stamps, m, from)", "m = j.sharedFor(in, stamps[:m], m, from)"),
 ("never_later", J, "in.stamps[in.first] <= stamp && !j.later(in)", "in.stamps[in.first] <= stamp"),
 ("later_any_stamp", J, "return ok && p.stamps[p.first+ahead] == in.stamps[k]", "return ok && ahead >= 0"),
 ("later_no_search", J, "return ok && p.stamps[p.first+ahead] == in.stamps[k]", "_ = ahead\n\treturn ok || !ok"),
 ("later_same_alignment", J, "in.alignments[k] <= p.alignments[p.first]", "in.alignments[k] < p.alignments[p.first]"),
 ("later_no_stamp_check", J, "in.stamps[k] != p.stamps[p.first] ||", "false ||"),
 ("bulk_last_lost", J, "in.last, in.added = ts[n-1], true", "in.added = true"),
 ("bulk_alignment_off", J, "in.alignments[from+k] = t.Alignment + telem.Alignment(k)", "in.alignments[from+k] = t.Alignment"),
 ("compact_keeps_alignments", J, "if in.alignments != nil {", "if false {"),
 ("never_waits", J, "return p.first < len(p.stamps)\n", "return p == nil\n"),
 ("node_never_wakes", N, "} else if n.join.Waits() {", "} else if false {"),
 ("inner_not_first", P, "if err = w.migratePrimary(ctx, k, pending); err != nil {", "if err = w.migratePrimary(ctx, k, nil); err != nil {"),
 ("stale_kept", P, "if c.Primary != nil && slices.Contains(result.Deps, *c.Primary) {", "if c.Primary != nil {"),
 ("good_picked_again", P, "if c.Primary != nil && slices.Contains(result.Deps, *c.Primary) {", "if c.Primary != nil && slices.Contains(result.Deps, *c.Primary) && false {"),
]
if len(sys.argv) == 1:
    print("later_any_stamp\nnever_waits\ninner_not_first\nshared_cut_stamps"); sys.exit()
for name, f, a, b in M:
    if sys.argv[1] in (name, "check"):
        s = open(f).read()
        if s.count(a) != 1:
            print("COUNT", name, s.count(a))
            if sys.argv[1] == name: sys.exit(1)
            continue
        if sys.argv[1] == name: open(f, "w").write(s.replace(a, b))
