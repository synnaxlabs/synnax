import json,re,sys
out=[]; total=0; kept=0
for suite in json.load(open(sys.argv[1])):
    for s in suite["SpecReports"] or []:
        if s["LeafNodeType"]!="It" or s["State"]=="skipped": continue
        t=s["RunTime"]/1e9; total+=t
        if t<2: kept+=t; continue
        text=" ".join((s["ContainerHierarchyTexts"] or [])+[s["LeafNodeText"]])
        out.append(re.escape(text).replace("\\ "," "))
        print("slow %.1fs %s"%(t,text[:110]))
open(sys.argv[2],"w").write("|".join(out)); print("specs %.0f s, fast part %.0f s"%(total,kept))
