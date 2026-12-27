# remote_play.py MODE...: builds and plays on server-2, from the folder zz_check of a check branch.
import json,os,subprocess,sys,time,re,base64,io,tarfile,concurrent.futures as cf
D=os.path.dirname(os.path.realpath(__file__)); ROOT=os.path.dirname(D); M=json.load(open(D+'/map.json')); P=ROOT+'/'+M['pkg']; T0=time.time()
OUT=os.environ.get('TMPDIR','/tmp')+'/plays'; os.makedirs(OUT,exist_ok=True)
def say(*a): print(f'[{time.time()-T0:.0f}s]',*a,flush=True)
def build(side,race=False,broken=True):
    rep={}
    for part in M['sides'][side]:
        if part=='faults' and not broken: continue
        for rel,f in M['parts'][part].items(): rep[f'{ROOT}/{rel}']=f'{D}/{f}' if f else ''
    j=f'{OUT}/{side}{int(race)}.overlay'; json.dump({'Replace':rep},open(j,'w')); b=f'{OUT}/{side}{"-race" if race else ""}.test'
    r=subprocess.run(['go','test','-c','-overlay',j,'-o',b]+(['-race'] if race else [])+['.'],cwd=P,capture_output=True,text=True)
    say('build',side,'race' if race else '',r.returncode,r.stderr[-3000:])
    return b if r.returncode==0 else None
def play(b,side,brk,files,tag='',focus=None,cpu='4',limit=150,extra=()):
    n=(brk or 'GOOD')+tag; j=f'{OUT}/{side}-{n}.report'; t=time.time(); how='ok'
    cmd=[b,f'-test.run=^{M["test"]}$','--ginkgo.no-color',f'--ginkgo.timeout={limit-50}s','--ginkgo.grace-period=2s','--ginkgo.json-report='+j,'--ginkgo.focus-file=/('+'|'.join(f[:-3] for f in files)+r')\.go$',*extra]
    if focus: cmd.append('--ginkgo.focus='+focus)
    try:
        r=subprocess.run(cmd,cwd=P,env=dict(os.environ,BREAK=brk,GOMAXPROCS=cpu),capture_output=True,text=True,errors='replace',timeout=limit); out=r.stdout+r.stderr
    except subprocess.TimeoutExpired as e: how='HANG'; out=(e.stdout or b'').decode(errors='replace')
    body,other,cnt,titles={},{},0,[]
    if os.path.exists(j):
        for s in json.load(open(j))[0]['SpecReports']:
            if s['State'] in('skipped','pending'): continue
            f=s.get('Failure') or {}; l=f.get('Location') or {}; at=f"{l.get('FileName','').split('/')[-1]}:{l.get('LineNumber')}"
            if s['LeafNodeType']!='It':
                if s['State']!='passed': other[s['LeafNodeType']]=at
                continue
            cnt+=1; t2=' / '.join([*(s['ContainerHierarchyTexts'] or []),s['LeafNodeText']])
            if not brk: titles.append([s['LeafNodeLocation']['FileName'].split('/')[-1],s['LeafNodeLocation']['LineNumber'],t2,round(s['RunTime']/1e9,2)])
            if s['State']=='passed': continue
            (body if s['State'] in('failed','panicked') and f.get('FailureNodeType')=='It' else other)[t2]=f"{s['State']} {at}"
        os.remove(j)
    elif how=='ok': how='NO REPORT'
    res=dict(how=how,n=cnt,s=round(time.time()-t),body=body,other=other,races=out.count('DATA RACE'))
    if titles: res['titles']=titles
    if how!='ok' or not brk and (body or other) or res['races']: res['tail']=out[-6000:]
    json.dump(res,open(f'{OUT}/{side}-{n}.json','w')); return res
def pack():
    b=io.BytesIO()
    with tarfile.open(fileobj=b,mode='w:xz') as t:
        for f in sorted(os.listdir(OUT)):
            if f.endswith('.json'): t.add(f'{OUT}/{f}',f)
    print('RESULT '+base64.b64encode(b.getvalue()).decode(),flush=True)
def faults(sides,limit,skip):
    bins={s:build(s) for s in sides}
    if not all(bins.values()): return
    for s in sides:
        r=play(bins[s],s,'',M['files'][s]); say(s,'GOOD',r['how'],r['n'],'specs',r['s'],'s, red',len(r['body']),len(r['other']))
    jobs=[(s,i) for i in M['ids'] if i not in skip for s in sides]; T=time.time(); left=[]
    def one(a):
        s,i=a
        if time.time()-T>limit: left.append(a); return
        r=play(bins[s],s,i,M['files'][s]); say(f"{s} {i}: {r['how']} {r['n']} in {r['s']}s, red {len(r['body'])}, other {len(r['other'])}")
    with cf.ThreadPoolExecutor(3) as ex: list(ex.map(one,jobs))
    say(len(left),'left')
def many(side,name,times,brk='',race=True):
    b=build(side,race=race,broken=bool(brk))
    if not b: return
    F=M['many'][name]
    def one(k): return play(b,side,brk,F['files'],f'-{name}-{k}',F.get('focus'),limit=F.get('limit',240),extra=('--ginkgo.randomize-all',f'--ginkgo.seed={k+1}'))
    with cf.ThreadPoolExecutor(3) as ex: R=list(ex.map(one,range(times)))
    red={}
    for r in R:
        for t in [*r['body'],*r['other']]: red[t]=red.get(t,0)+1
    say(f"MANY {side} {name} {brk}: {len(R)} plays, {sum(r['n'] for r in R)} specs, not ok {[r['how'] for r in R if r['how']!='ok']}, races {sum(r['races'] for r in R)}, red {red}")
for a in sys.argv[1:]:
    k,*v=a.split(':')
    if k=='faults': faults(v[0].split(','),int(v[1]),set(v[2].split(',')) if len(v)>2 else set())
    if k=='trace':
        b=build('trace')
        if not b: continue
        os.environ['TRACE']=OUT+'/trace.txt'
        for n in range(2): r=play(b,'trace','',M['files']['trace'],f'-{n}'); say('trace',r['how'],r['n'],len(r['body']),len(r['other']))
        os.environ['TRACE']=''; json.dump(sorted(set(open(OUT+'/trace.txt').read().splitlines())),open(OUT+'/calls.json','w'))
    if k=='only':
        b=build(v[0])
        if not b: continue
        for i in v[1].split(','):
            r=play(b,v[0],i,M['files'][v[0]]); say(v[0],i,r['how'],r['n'],r['body'],r['other'])
    if k=='many': many(v[0],v[1],int(v[2]),v[3] if len(v)>3 else '',race=len(v)<5)
pack()
