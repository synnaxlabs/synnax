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
 'gained-own':lambda:sub('if !g.Own {','if false {'),
 'gained-max':lambda:sub('end = max(end, g.End)','end = g.End'),
 'floor-reads-end':lambda:sub('w.st.Gained(k).Stored > w.floor','w.st.Gained(k).End > w.floor'),
 'st-carried':on(W,'r.own = r.own && !c.carried',''),
 'st-own':on(W,'						own:   own,\n','						own:   true,\n'),
 'st-first':on(W,'first: start.first,\n						end:','first: last,\n						end:'),
 'st-bounded':on(W,'if cl.w == w && !cl.pinned && !cl.bounded {\n					cl.store','if cl.w == w && !cl.pinned {\n					cl.store'),
 'st-pinned':on(W,'if cl.w == w && !cl.pinned && !cl.bounded {\n					cl.store','if cl.w == w && !cl.bounded {\n					cl.store'),
 'mg-later':on(W,'if o.end < r.end || o.end == r.end && r.own {','if o.end > r.end || o.end == r.end && r.own {'),
 'mg-never':on(W,'if o.end < r.end || o.end == r.end && r.own {','if false {'),
 'mg-tie':on(W,'o.end < r.end || o.end == r.end && r.own','o.end < r.end'),
 'mg-first':on(W,'o.first = min(r.first, o.first)','_ = min(r.first, o.first)'),
 'mg-first-own':on(W,'if r.own && o.own && r.end != 0 {','if r.end != 0 {'),
 'mg-first-void':on(W,'if r.own && o.own && r.end != 0 {','if r.own && o.own {'),
 'cut-void-own':on(W,'return storedRecord{own: r.own}','return storedRecord{}'),
 'cut-edge':on(W,'if end <= r.first {','if end < r.first {'),
 'cut-end':on(W,'	r.end = min(r.end, end)\n	return r\n','	return r\n'),
 'keep-cut-left':on(W,'w.left[key].cut(end).merge(r.cut(end))','w.left[key].merge(r.cut(end))'),
 'keep-cut-new':on(W,'w.left[key].cut(end).merge(r.cut(end))','w.left[key].cut(end).merge(r)'),
 'keep-drop':on(W,'	ch, ok := w.s.core.channels[key]\n	if !ok {\n		return\n	}\n	if w.left','	ch := w.s.core.channel(key)\n	if w.left'),
 'gain-left':on(W,'r := w.left[key].cut(end)','r := storedRecord{}'),
 'gain-cut-left':on(W,'r := w.left[key].cut(end)','r := w.left[key]'),
 'gain-open':on(W,'if stored := o.stored[key]; stored != nil {','if stored := o.stored[key]; stored != nil && o == w {'),
 'gain-self':on(W,'if stored := o.stored[key]; stored != nil {','if stored := o.stored[key]; stored != nil && o != w {'),
 'gain-cut-open':on(W,'r = r.merge(stored.cut(end))','r = r.merge(*stored)'),
 'pass-empty':on(W,'to.gained[key] = Gain{Own: true}','_ = Gain{Own: true}'),
 'pass-empty-lists':on(W,'if to.gained[key].Stored == 0 && w.lists(key) {','if to.gained[key].Stored == 0 {'),
 'pass-carried':on(W,'c.stored, c.carried = nil, !to.lists(key)','c.stored, c.carried = nil, false'),
 'pass-stored':on(W,'c.stored, c.carried = nil, !to.lists(key)','c.carried = !to.lists(key)'),
 'close-lists':on(W,'if o.lists(key) {\n				o.keepLeft','if true {\n				o.keepLeft'),
 'close-left':on(W,'if o.lists(key) {\n				o.keepLeft','if false {\n				o.keepLeft'),
 'close-self':on(W,'	s.writers = slices.DeleteFunc(s.writers, func(o *Writer) bool { return o == r.w })\n',''),
 'floor-stamps':lambda:sub('w.stamps != nil || w.adapt','w.adapt'),
 'floor-adapt':lambda:sub(' || w.adapt != nil',''),
 'floor-unstored':lambda:sub(' || w.unstored',''),
 'floor-max':lambda:sub('w.floor, w.judge = max(w.floor, end), w.mayMove != nil','w.floor, w.judge = end, w.mayMove != nil'),
 'raise-last':lambda:sub('at := max(w.floor, w.last+1)','at := w.floor'),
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
}
if len(sys.argv)==1: print(' '.join(M)); sys.exit()
if sys.argv[1]=='check':
    for n,m in M.items():
        use(F)
        try: m()
        except AssertionError as e: print('COUNT',n,e)
    sys.exit()
M[sys.argv[1]](); open(f,'w').write(T)
