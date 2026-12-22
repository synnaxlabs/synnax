set -u
C=pkg/service/framer/calculation/calculator/calculator.go
echo "== AS IT IS"; bash ../mutants/split_live.sh
echo "== REPAIR TAKEN OUT"
sed -i 's/c.join.more = cycles < c.state.channel.MostAdded()/c.join.more = false/' $C; git diff --shortstat -- $C
bash ../mutants/split_live.sh; git checkout -- $C
