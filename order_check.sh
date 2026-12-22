# The new spec 10 times on the head, then 5 times with the two sends of flush swapped.
export LC_ALL=C; cd core
T() { go tool ginkgo --no-color --focus "$2" --repeat $3 --timeout 6m ./pkg/service/framer/streamer > ../o.out 2>&1; echo "__$1 $? passes=$(grep -ac 'Test Suite Passed\|SUCCESS!' ../o.out) $(grep -aE '\[FAIL\]|Failed to compile|\.go:[0-9]+:[0-9]+: ' ../o.out | head -1 | cut -c1-200)"; grep -aA6 'to be <=' ../o.out | head -4; }
T head "Should send a calculation after the samples of its input" 9
(cd .. && python3 -I gap_check.py 12978 order); for i in 1 2 3; do T swapped-$i "Should send a calculation after the samples of its input" 0; done
