export LC_ALL=C
A="A writer whose clock is behind|Check: which writer moves|Check: the writer that a waiting"; B="Handoff|Pause moves|Takeover"
T() { go tool ginkgo --no-color --procs 4 --timeout 8m --focus "$2" . > out.txt 2>&1; c=$?; echo "__$1 $c $(grep -aE '^Ran|Failed to compile' out.txt | tail -1 | cut -c1-70) $(grep -aE '\[FAIL\]|\[PANICKED|\.go:[0-9]+:[0-9]+: ' out.txt | head -1 | cut -c1-170)"; return $c; }
T none "$A"
for m in $(cd .. && python3 -I cesium/mutants_check.py); do
  (cd .. && python3 -I cesium/mutants_check.py "$m") || { echo "__$m NOT_APPLIED"; continue; }
  T "$m" "$A" && echo "$m" >> alive.txt
  git checkout -q -- writer_floor.go internal/state/writer.go
done
echo "__alive $(tr '\n' ' ' < alive.txt)"
T none-wide "$B"
for m in $(cat alive.txt); do
  (cd .. && python3 -I cesium/mutants_check.py "$m"); T "$m-wide" "$B"; go tool ginkgo --no-color --timeout 5m ./internal/state > out.txt 2>&1; echo "__$m-state $?"
  git checkout -q -- writer_floor.go internal/state/writer.go
done
echo __end
