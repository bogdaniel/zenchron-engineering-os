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
    # A failed review must not leave a verdict (#962): check the process and the envelope before reading one.
    if r.returncode!=0:
        sys.exit(f"reviewer exited {r.returncode}: {r.stderr.strip()[-500:]}")
    env=json.loads(r.stdout)
    if env.get('is_error') is not False:
        sys.exit(f"reviewer reported an error: {str(env.get('result'))[-500:]}")
    body=env.get('result','')
    verdict=json.loads(body[body.find('{'):body.rfind('}')+1])
    findings=verdict.get('findings')
    if verdict.get('verdict') not in ('accept','block') or not isinstance(findings,list) or not all(
            isinstance(f,dict) and f.get('severity') in ('high','medium','low') for f in findings):
        sys.exit(f"reviewer returned an invalid verdict: {body[-500:]}")
    record={'case':case,'arm':arm,'sample':i,'candidate':cand,'base':base,'review':verdict,
            'usage':env.get('usage'),'cost_usd_reported':env.get('total_cost_usd')}
    # Replace any earlier review only once this one is complete.
    with open(out+'.tmp','w') as f:
        json.dump(record,f,indent=1)
    os.replace(out+'.tmp',out)
    print(case,arm,i,verdict['verdict'],[f['severity'] for f in findings])
finally:
    shutil.rmtree(work,ignore_errors=True)
