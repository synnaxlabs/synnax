F="Handoff|Check: a handoff on the pointer log|Check: a writer against a clock whose first|With stored data past the start|Data with as many samples as the lost range"
T() {
  go tool ginkgo --no-color --procs 4 --timeout 6m ./internal/state > out.txt 2>&1; a=$?
  go tool ginkgo --no-color --procs 4 --timeout 6m --focus "$F" . > out2.txt 2>&1; b=$?
  echo "__$1 state $a cesium $b $(cat out.txt out2.txt | grep -aE '^Ran|Failed to compile' | cut -c1-60 | tr '\n' ' ')"
  cat out.txt out2.txt | grep -aE '\[FAIL\]|\.go:[0-9]+:[0-9]+: ' | head -3 | cut -c1-200
}
T none
for m in $(cd .. && python3 -I cesium/mutants_check.py); do
  (cd .. && python3 -I cesium/mutants_check.py "$m") || { echo "__$m NOT_APPLIED"; continue; }
  T "$m"; git checkout -q -- internal/state/writer.go writer_log.go
done
echo __end
