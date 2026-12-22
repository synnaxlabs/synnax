set -u
T=pkg/service/arc/task/task_test.go
G="ginkgo --no-color --timeout 20m --focus=Peak:.one.series ./pkg/service/arc/task"
git rev-parse HEAD
echo "== PEAK main"
python3 -I ../mutants/arc_peak.py $T main && go tool $G; echo "rc $?"
git checkout -- $T
echo "== PEAK 0.62.1"
OLD="$HOME/factory-bench/checker-peak-0621"
git fetch -q origin refs/tags/core/v0.62.1 && git rev-parse "FETCH_HEAD^{commit}"
mkdir -p "$OLD" && git archive "FETCH_HEAD^{commit}" core cesium gorp x freighter arc alamos oracle schemas | tar -x -C "$OLD"
python3 -I ../mutants/arc_peak.py "$OLD/core/$T" old
(cd "$OLD/core" && go test ./pkg/service/arc/task -count=1 -timeout 20m -ginkgo.no-color -ginkgo.v '-ginkgo.focus=Peak:.one.series'); echo "rc $?"
echo "== SPLIT main"
bash ../mutants/split_live.sh
