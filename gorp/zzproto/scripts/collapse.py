import subprocess,sys,collections
S='/private/tmp/claude-501/s/632993562906/scratchpad/'
def split_args(s):
    out=[];depth=0;cur=''
    for ch in s:
        if ch in '[({': depth+=1
        if ch in '])}': depth-=1
        if ch==',' and depth==0: out.append(cur);cur=''
        else: cur+=ch
    out.append(cur);return out
def analyze(f):
    out=subprocess.run(['go','tool','nm','-size',f],capture_output=True,text=True).stdout
    funcs=0;gorp=0;st=0;norm=set()
    for line in out.splitlines():
        p=line.split(None,3)
        if len(p)<4 or p[2]!='T': continue
        funcs+=1
        name=p[3]
        if 'synnaxlabs/gorp.' not in name or 'go.shape' not in name: continue
        i=name.find('[',name.find('synnaxlabs/gorp.'))
        if i<0: continue
        gorp+=1
        d=0
        for j in range(i,len(name)):
            if name[j]=='[': d+=1
            elif name[j]==']':
                d-=1
                if d==0: break
        args=split_args(name[i+1:j])
        if any(a.strip().startswith('go.shape.struct') for a in args):
            st+=1
            norm.add(name[:i]+'['+','.join('S' if a.strip().startswith('go.shape.struct') else a for a in args)+']'+name[j+1:])
    return funcs,gorp,st-len(norm)
rows=[]
for line in open(sys.argv[1]):
    if '|' not in line: continue
    p,f=line.strip().split('|',1)
    if not f or 'synnaxlabs/synnax' not in p: continue
    pass
    rows.append((p,)+analyze(f))
tot=sum(r[1] for r in rows); g=sum(r[2] for r in rows); rem=sum(r[3] for r in rows)
big=[r for r in rows if r[3]>5000]
print('packages',len(rows),'functions',tot,'gorp shaped',g,'removable',rem,'packages with >5000 removable',len(big))
for r in sorted(rows,key=lambda r:-r[3])[:5]: print(r)
