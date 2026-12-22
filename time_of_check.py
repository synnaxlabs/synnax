import sys
T='core/pkg/service/calculation/compiler/time.go'; CP='core/pkg/service/calculation/compiler/compile.go'
K='core/pkg/service/framer/calculation/calculator/calculator.go'
ST='arc/go/stl/channels/state.go'; CH='arc/go/stl/channels/channels.go'; N='arc/go/stl/wasm/node.go'
M={
 'format-off':(T,'		parts = append(parts, p.Tokens)\n','		_ = p\n'),
 'spaces':(T,'return t.GetChannel() == antlr.TokenDefaultChannel','return t != nil'),
 'local-input':(T,'if scope.Captures(name) {','if name == "" && scope.Captures(name) {'),
 'channel-input':(T,'if refs.named.Contains(name) {','if name == "" && refs.named.Contains(name) {'),
 'values-kept':(T,'refs.timed[key] > 0\n','refs.timed[key] > 1<<30\n'),
 'values-lost':(T,'refs.read[key] == refs.timed[key] &&','refs.read[key] >= refs.timed[key] &&'),
 'count-off':(T,'if len(edits) != len(calls) {','if len(edits) > len(calls) {'),
 'order-twice':(T,'if refs.timed[key] == 0 {','if refs.timed[key] >= 0 {'),
 'join-times':(CP,'				mod.JoinTimes.Add(i)\n','				_ = i\n'),
 'load-value':(K,'if times.Contains(i) {','if times.Contains(-1 - i) {'),
 'ingest-arrival':(ST,'		if b.arrival != nil {\n			b.arrival = append(b.arrival, telem.Series{})\n		}\n','		b.arrival = nil\n'),
 'keep-arrival':(ST,'			b.arrival[n] = b.arrival[i]\n','			_ = i\n'),
 'arrival-again':(ST,'if stamps := b.arrival[i]; len(stamps.Data) > 0 {','if stamps := b.arrival[i]; len(stamps.Data) > 1<<30 {'),
 'stamp-first':(ST,'return times.ValueAt[telem.TimeStamp](-1)','return times.ValueAt[telem.TimeStamp](0)'),
 'convert-off':(CH,'out, err = timeSeries, s.state.conversionError(s.currKey, out)','out = timeSeries'),
 'arrived-ignored':(ST,'if b.arrivedTo == b.ingested {','if b.arrivedTo == b.ingested && b.arrived < 0 {'),
 'arrived-always':(ST,'if b.arrival == nil || len(b.arrival[len(b.arrival)-1].Data) == 0 {','if b != nil {'),
 'arrived-all':(ST,'	ps.arrivals = ps.arrivals[:0]\n','	_ = 0\n'),
 'reserve-off':(N,'	n.channels.SetReserveStamps(ctx.ReserveStamps)\n',''),
}
if len(sys.argv)==1: print(' '.join(M)); sys.exit()
f,a,b=M[sys.argv[1]]; t=open(f).read(); assert t.count(a)==1,(sys.argv[1],t.count(a)); open(f,'w').write(t.replace(a,b))
