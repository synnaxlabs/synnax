set -u
P=./pkg/service/framer; J=../arc/go/join/automatic.go
NEW='Check:.a.calculation.opened.while.its.inputs.stream.Should.give.an.output.at.each.stamp'
G="go tool ginkgo --no-color --timeout 25m"
git rev-parse HEAD
echo "== 1 old assertion, pause"; PROOF_PAUSE=1 $G --focus='Proof:.a.pause' $P; echo "rc $?"
echo "== 2 old assertion, no pause"; $G --focus='Proof:.a.pause' $P; echo "rc $?"
echo "== 3 new spec"; $G --focus="$NEW" $P; echo "rc $?"
python3 - <<'EOP'
p="../arc/go/join/automatic.go"; s=open(p).read()
a="				j.emitSettled(place, end, out)\n"; assert s.count(a)==1
open(p,"w").write(s.replace(a, a+"				if j.live {\n					j.emitHeld(j.last, a.passed, out)\n				}\n"))
EOP
git diff --shortstat -- $J
echo "== 4 new spec, a stamp twice"; $G --focus="$NEW" $P; echo "rc $?"; git checkout -- $J
python3 - <<'EOP'
p="../arc/go/join/automatic.go"; s=open(p).read()
a="	return t.arrived + telem.TimeStamp(limit) + 1\n"; assert s.count(a)==1
open(p,"w").write(s.replace(a, "	return t.arrived + telem.TimeStamp(limit)*0 + 1\n"))
EOP
git diff --shortstat -- $J
echo "== 5 new spec, stopped at once"; $G --focus="$NEW" $P; echo "rc $?"; git checkout -- $J
git status --short | head -3
