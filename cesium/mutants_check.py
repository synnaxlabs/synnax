import sys
F='cesium/writer_floor.go'; W='cesium/internal/state/writer.go'; V='core/pkg/distribution/framer/writer/moved.go'
f=F; T=open(f).read()
def use(path):
    global f,T
    f=path; T=open(f).read()
def on(path,old,new):
    def go():
        use(path); sub(old,new)
    return go
def sub(old,new):
    global T
    assert T.count(old)==1,(old,T.count(old)); T=T.replace(old,new)
M={
 'floor-stamps':lambda:sub('w.stamps != nil || w.adapt','w.adapt'),
 'floor-adapt':lambda:sub(' || w.adapt != nil',''),
 'floor-unstored':lambda:sub(' || w.unstored',''),
 'floor-max':lambda:sub('w.floor, w.judge = max(w.floor, end), w.mayMove != nil','w.floor, w.judge = end, w.mayMove != nil'),
 'floor-keeps-past':lambda:sub('return w.st.Gained(k).End > w.floor','return false && w.st.Gained(k).End > w.floor'),
 'floor-drops-always':lambda:sub('return w.st.Gained(k).End > w.floor','return true || w.st.Gained(k).End > w.floor'),
 'gain-clock':lambda:sub('if k == w.clock {\n				continue','if k == w.clock && w.floor < 0 {\n				continue'),
 'gain-some-keys':lambda:sub('			return 0\n		}\n		g := w.st','			continue\n		}\n		g := w.st'),
 'gain-two-sessions':lambda:sub('g.Session == 0 || (from.Session != 0 && g.Session != from.Session)','g.Session == 0'),
 'gain-no-session':lambda:sub('g.Session == 0 || (from','(from'),
 'gain-max':lambda:sub('max(from.End, g.End)','g.End'),
 'raise-last':lambda:sub('at := max(w.floor, w.last+1)','at := w.floor'),
 'raise-sent':lambda:sub('	w.sent = w.in.last\n','	w.sent = max(w.sent, 0)\n'),
 'raise-floor-stays':lambda:sub('	if w.in.first >= at {\n		w.floor = 0\n','	if w.in.first >= at {\n'),
 'raise-clone':lambda:sub('s.Data = bytes.Clone(s.Data)','_ = bytes.Clone(s.Data)'),
 'raise-shallow':lambda:sub('fr = fr.ShallowCopy()','_ = fr.ShallowCopy()'),
 'raise-held':lambda:sub(' || w.in.held',''),
 'in-largest':lambda:sub('in.largest = max(in.largest, telem.TimeSpan(at-stamp(i)))','in.largest = telem.TimeSpan(at - stamp(i))'),
 'in-moved':lambda:sub('in.moved, in.step = int64(i), 0','in.moved, in.step = int64(n), 0'),
 'in-step-kept':lambda:sub('in.moved, in.step = int64(i), 0','in.moved = int64(i)'),
 'in-step-border':lambda:sub('for i++; i < n; i++ {','for i = max(i, 1); i < n; i++ {'),
 'in-next':lambda:sub('	if i == n {\n		return at','	if i == n {\n		return at - 1'),
 'in-next-none':lambda:sub('	if i == n {\n		return at','	if i == n {\n		return 0'),
 'take-raised':lambda:sub('	w.raised = false\n',''),
 'take-count':lambda:sub('			lk.moved = MovedSamples{}\n',''),
 'take-key':lambda:sub('			lk.moved.Key = lk.ch.Key\n',''),
 'store-moving':lambda:sub('	lk.moving = MovedSamples{}\n',''),
 'store-none':lambda:sub('	if lk.moving.Count == 0 {\n		return false','	if lk.moving.Count == 0 {\n		return true'),
 'add-largest':lambda:sub('m.Largest = max(m.Largest, largest)','m.Largest = largest'),
 'moving-last':lambda:sub('moving = moving || g.floor != 0','moving = g.floor != 0'),
 'judge-never':lambda:sub('if w.judge && !w.mayMove(first) {','if w.judge && !w.mayMove(first) && false {'),
 'judge-always':lambda:sub('	w.judge = false\n','	w.judge = w.judge || false\n'),
 'judge-no-rule':lambda:sub('max(w.floor, end), w.mayMove != nil','max(w.floor, end), false'),
 'state-own-taken':on(W,'w.own = max(w.own, p.Last+1)','w.own = max(w.own, 0*p.Last)'),
 'state-own-max':on(W,'w.own = max(w.own, p.Last+1)','w.own = p.Last + 1'),
 'state-own-clock':on(W,'	w.own = first\n',''),
 'state-own-given':on(W,'		to.own = start\n',''),
 'state-own-none':on(W,'(end == 0 || end > w.own)','true'),
 'state-own-zero':on(W,'(end == 0 || end > w.own)','end > w.own'),
 'state-own-equal':on(W,'(end == 0 || end > w.own)','(end == 0 || end >= w.own)'),
 'state-lists':on(W,'if w.lists(key) && (end == 0','if (end == 0'),
 'state-gained':on(W,'if gained.End != 0 && gained.End >= end {','if gained.End != 0 && gained.End > end {'),
 'state-left':on(W,'g.End >= min(ch.left.End, ch.last()+1)','g.End >= ch.left.End'),
 'state-left-any':on(W,'if g.End != 0 && g.End >= min(ch.left.End, ch.last()+1) {','if g.End != 0 {'),
 'state-cut':on(W,'end < g.End {','end < g.End && false {'),
}
if len(sys.argv)==1: print(' '.join(M)); sys.exit()
if sys.argv[1]=='check':
    for n,m in M.items():
        use(F)
        try: m()
        except AssertionError as e: print('COUNT',n,e)
    sys.exit()
M[sys.argv[1]](); open(f,'w').write(T)
