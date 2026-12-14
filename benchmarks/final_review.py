"""Independent final review of one benchmark candidate with Claude Code (signed-in CLI; no API key).

usage: final_review.py <case> <arm> <sample> <repository> <base> <candidate> <out.json>
The same prompt (final-review-prompt.md) and read-only tools are used for both arms.
out.json always describes this attempt: "outcome" is "reviewed" with the review, or "failed" with the error and no
review, so a failed re-review never leaves an earlier verdict behind (#962).
"""
import json,subprocess,sys,os,shutil,tempfile
case,arm,i,repo,base,cand,out=sys.argv[1:8]
here=os.path.dirname(os.path.abspath(__file__))
task=json.load(open(os.path.join(here,"cases-v1",f"{case}.json")))
text=task.get('task') or task.get('changed_task') or task.get('second_task') or ''
prompt=open(os.path.join(here,'final-review-prompt.md')).read().replace('{{TASK}}',text).replace('{{BASE}}',base)
SEVERITIES=('high','medium','low')

def save(record):
    with open(out+'.tmp','w') as f:
        json.dump({'case':case,'arm':arm,'sample':i,'candidate':cand,'base':base,**record},f,indent=1)
    os.replace(out+'.tmp',out)

def review(directory):
    """Runs the reviewer and returns (verdict, envelope), or raises ValueError when the review is not complete."""
    r=subprocess.run(['claude','-p',prompt,'--output-format','json','--allowedTools','Read,Grep,Glob,Bash(git diff:*),Bash(git log:*),Bash(go vet:*),Bash(go test:*)'],
        cwd=directory,capture_output=True,text=True,timeout=1800,stdin=subprocess.DEVNULL)
    if r.returncode!=0:
        raise ValueError(f"reviewer exited {r.returncode}: {r.stderr.strip()[-500:]}")
    env=json.loads(r.stdout)
    if not isinstance(env,dict) or env.get('type')!='result' or env.get('subtype')!='success' \
            or env.get('is_error') is not False or not isinstance(env.get('result'),str):
        raise ValueError(f"reviewer did not return a complete successful envelope: {r.stdout[-500:]}")
    # The prompt asks for exactly one JSON object and nothing else.
    verdict=json.loads(env['result'])
    findings=verdict.get('findings') if isinstance(verdict,dict) else None
    if not isinstance(findings,list) or not all(
            isinstance(f,dict) and f.get('severity') in SEVERITIES and isinstance(f.get('title'),str) for f in findings):
        raise ValueError(f"reviewer returned invalid findings: {env['result'][-500:]}")
    # The prompt's invariant: block exactly when a high or medium finding must be fixed.
    blocking=any(f['severity']!='low' for f in findings)
    if verdict.get('verdict')!=('block' if blocking else 'accept'):
        raise ValueError(f"verdict {verdict.get('verdict')!r} contradicts its findings: {env['result'][-500:]}")
    return verdict,env

# Nothing from an earlier attempt survives at the output path, even if this one is killed.
if os.path.exists(out):
    os.remove(out)
work=tempfile.mkdtemp(prefix='finalreview-')
try:
    subprocess.run(['git','clone','-q',repo,work+'/r'],check=True)
    subprocess.run(['git','-C',work+'/r','checkout','-q',cand],check=True)
    verdict,env=review(work+'/r')
except (ValueError,subprocess.SubprocessError,OSError) as error:
    save({'outcome':'failed','error':str(error)[-1000:]})
    sys.exit(f"final review failed: {error}")
finally:
    shutil.rmtree(work,ignore_errors=True)
save({'outcome':'reviewed','review':verdict,'usage':env.get('usage'),'cost_usd_reported':env.get('total_cost_usd')})
print(case,arm,i,verdict['verdict'],[f['severity'] for f in verdict['findings']])
