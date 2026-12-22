set -u
git rev-parse HEAD
G="go tool ginkgo --no-color --timeout 25m"
echo "== 1 pause 3.2 s"; PROOF_PAUSE=1 $G --focus='Proof:.a.pause' ./pkg/service/framer; echo "rc $?"
echo "== 2 no pause"; $G --focus='Proof:.a.pause' ./pkg/service/framer; echo "rc $?"
