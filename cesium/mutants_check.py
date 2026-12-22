import sys
f='cesium/internal/state/writer.go'
L=open(f).read().split('\n')
def sub(line,old,new):
    assert L[line-1].count(old)==1,(line,L[line-1]); L[line-1]=L[line-1].replace(old,new)
M={
 'rule-last-sample':lambda:sub(498,'.last()+1)','.last())'),
 'rule-own-start':lambda:sub(498,'max(w.cfg.Start, w.s.core.channel(key).last()+1)','w.cfg.Start'),
 'handTo-check':lambda:sub(1972,'to.startAfter(key)','to.cfg.Start'),
 'passClaim':lambda:sub(2012,'to.startAfter(key)','to.cfg.Start'),
 'moveTo-check':lambda:sub(2087,'to.startAfter(key)','to.cfg.Start'),
 'moveTo-takeover':lambda:sub(2093,'to.startAfter(key)','to.cfg.Start'),
 'claimFree-check':lambda:sub(2143,'w.startAfter(key)','w.cfg.Start'),
 'claimFree-claim':lambda:sub(2157,'w.startAfter(key)','w.cfg.Start'),
 'moveTo-keeps-last':lambda:sub(2095,'delete(w.last, key)',''),
}
G='cesium/writer_log.go'
W=open(G).read()
def rise(old,new,nth=0):
    global W
    parts=W.split(old); assert len(parts)>nth+1,(old,len(parts))
    W=old.join(parts[:nth+1])+new+old.join(parts[nth+1:])
R={
 'rise-never':lambda:rise('	lk.rising = true\n	seg, ok := w.openSegment(lk)\n	if !ok {','	lk.rising = true\n	seg, ok := w.openSegment(lk)\n	if !ok || true {'),
}
M.update(R)
if len(sys.argv)==1: print(' '.join(M)); sys.exit()
M[sys.argv[1]]()
open(f,'w').write('\n'.join(L)); open(G,'w').write(W)
