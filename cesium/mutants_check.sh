F="A writer whose clock is behind|Handoff|Pause moves"
T() { go tool ginkgo --no-color --procs 4 --timeout 6m --focus "$F" . > out.txt 2>&1; c=$?; echo "__$1 $c $(grep -aE '^Ran|Failed to compile' out.txt | head -1 | cut -c1-90)"; [ $c = 0 ] || grep -aE '\[FAIL\]|\.go:[0-9]+:[0-9]+: ' out.txt | head -3 | cut -c1-200; }
T none; T none2
for m in $(cd .. && python3 -I cesium/mutants_check.py); do
  (cd .. && python3 -I cesium/mutants_check.py "$m") || { echo "__$m NOT_APPLIED"; continue; }
  T "$m"; git checkout -q -- writer_floor.go
done
echo __end
