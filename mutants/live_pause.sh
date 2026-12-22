set -u
P=./pkg/service/framer; F=pkg/service/framer/use_cases_check_test.go
G="go tool ginkgo -v --no-color --timeout 25m --focus=Should.equal.history.across.a.pause.of.both"
git rev-parse HEAD
echo "== 1 as it is"; $G $P; echo "rc $?"
sed -i 's/pause = 3200 \* time.Millisecond/pause = 20 * time.Millisecond/' $F; git diff --shortstat -- $F
echo "== 2 no pause"; $G $P; echo "rc $?"; git checkout -- $F
