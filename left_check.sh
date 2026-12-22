export LC_ALL=C
(cd cesium && go tool ginkgo --no-color -v --timeout 5m --focus "Check: the writer that a waiting writer waited for|Check: which writer moves|A writer whose clock is behind" .); echo "__cesium $?"
(cd core && go tool ginkgo --no-color -v --timeout 5m --focus "Check: old stamps after another writer" ./pkg/distribution/framer/writer); echo "__late $?"
