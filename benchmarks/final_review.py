"""Independent final review of one benchmark candidate with Claude Code (signed-in CLI; no API key).

usage: final_review.py <case> <arm> <sample> <repository> <base> <candidate> <out.json>
The same prompt (final-review-prompt.md) and read-only tools are used for both arms.
"""
import json,subprocess,sys,os,shutil,tempfile
case,arm,i,repo,base,cand,out=sys.argv[1:8]
here=os.path.dirname(os.path.abspath(__file__))
task=json.load(open(os.path.join(here,"cases-v1",f"{case}.json")))
text=task.get('task') or task.get('changed_task') or task.get('second_task') or ''
prompt=open(os.path.join(here,'final-review-prompt.md')).read().replace('{{TASK}}',text).replace('{{BASE}}',base)
work=tempfile.mkdtemp(prefix='finalreview-')
try:
    subprocess.run(['git','clone','-q',repo,work+'/r'],check=True)
    subprocess.run(['git','-C',work+'/r','checkout','-q',cand],check=True)
    r=subprocess.run(['claude','-p',prompt,'--output-format','json','--allowedTools','Read,Grep,Glob,Bash(git diff:*),Bash(git log:*),Bash(go vet:*),Bash(go test:*)'],
        cwd=work+'/r',capture_output=True,text=True,timeout=1800,stdin=subprocess.DEVNULL)
    env=json.loads(r.stdout)
    body=env.get('result','')
    s=body[body.find('{'):body.rfind('}')+1]
    verdict=json.loads(s)
    json.dump({'case':case,'arm':arm,'sample':i,'candidate':cand,'base':base,'review':verdict,
               'usage':env.get('usage'),'cost_usd_reported':env.get('total_cost_usd')},open(out,'w'),indent=1)
    print(case,arm,i,verdict['verdict'],[f['severity'] for f in verdict.get('findings',[])])
finally:
    shutil.rmtree(work,ignore_errors=True)
