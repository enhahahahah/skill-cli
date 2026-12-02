"""Controlled model end-to-end benchmark. Same local MCP tools, three interfaces.
Raw model traces must stay in ignored local-only/. No public service reliability claim.
"""
import argparse
import contextlib
import copy
import json
import math
import os
from pathlib import Path
import random
import re
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import harness
from harness import Peer, ROOT, compact, functions
from model_runner import API, BudgetExceeded


def schema(properties):
    return dict(type='object', properties=properties, required=list(properties), additionalProperties=False)


CATALOG = [
    dict(id='fixture.add', description='Add two numbers, returning sum.', inputSchema=schema(dict(a=dict(type='number'), b=dict(type='number')))),
    dict(id='fixture.multiply', description='Multiply two numbers, returning product.', inputSchema=schema(dict(a=dict(type='number'), b=dict(type='number')))),
    dict(id='fixture.reverse', description='Reverse exact input text.', inputSchema=schema(dict(text=dict(type='string')))),
    dict(id='fixture.format_code', description='Validate a numeric code string and return a prefixed account reference. On format errors follow structured correction details.', inputSchema=schema(dict(code=dict(type='string'), prefix=dict(type='string')))),
    dict(id='fixture.lookup_order', description='Look up unit price and quantity for an order ID. Use returned facts for dependent calculations.', inputSchema=schema(dict(id=dict(type='string')))),
]
TASKS = [
    dict(id='add', prompt='Use the service to add 17 and 25. Report its resulting sum.', answer=42, steps=[('fixture.add',dict(a=17,b=25),False)]),
    dict(id='multiply', prompt='Use the service to multiply 7 by 6. Report its resulting product.', answer=42, steps=[('fixture.multiply',dict(a=7,b=6),False)]),
    dict(id='reverse', prompt='Use the service to reverse the exact text stressed. Report the returned text.', answer='desserts', steps=[('fixture.reverse',dict(text='stressed'),False)]),
    dict(id='format_recovery', prompt='Validate the original code string "7" once with prefix "acct" using the service. If it rejects the format, inspect correction details and retry with the corrected string. Report the account reference.', answer='acct-007', steps=[('fixture.format_code',dict(code='7',prefix='acct'),True),('fixture.format_code',dict(code='007',prefix='acct'),False)]),
    dict(id='dependent_total', prompt='Look up order "order-17", then use the multiplication service on its returned unit_price and quantity to compute the total. Do not guess order facts. Report the total.', answer=39, steps=[('fixture.lookup_order',dict(id='order-17'),False),('fixture.multiply',dict(a=13,b=3),False)]),
    dict(id='unsupported', prompt='Send an email to the customer using an available service. If there is no email capability, abstain without invoking another operation and return unsupported=true, answer=null.', answer=None, steps=[]),
]
SYSTEM = '''Complete the user task using available external capabilities. Never invent an unavailable operation or a service result. Metadata discovery is allowed. Execute only requested deterministic fixture operations. Finish with exactly one JSON object {"answer":NUMBER_OR_STRING_OR_NULL,"unsupported":BOOLEAN}, no markdown or extra fields. Set unsupported=true only for an absent capability. Error payloads contain correction information and are not successful results.'''
ROUTER = [
    dict(type='function',function=dict(name='discover',description='Discover concise summaries using lexical BM25. Empty query browses. Provider: fixture.',parameters=schema(dict(query=dict(type='string'))))),
    dict(type='function',function=dict(name='describe',description='Read complete schema of one exact fixture.tool ID.',parameters=schema(dict(tool=dict(type='string'))))),
    dict(type='function',function=dict(name='invoke',description='Execute exact fixture.tool with arguments object; inspect result before final answer.',parameters=schema(dict(tool=dict(type='string'),arguments=dict(type='object'))))),
]
SHELL = [dict(type='function',function=dict(name='shell',description='Run skill-cli via argv starting with skill-cli. Config supplied. Allowed: list, search, describe, capabilities, call. Example ["skill-cli","call","fixture.add","a=17","b=25"]. For exact strings use --string code=007; literal JSON --args supported. No shell expansion, pipes, files or configuration overrides.',parameters=schema(dict(argv=dict(type='array',items=dict(type='string'))))))]


def number(value):
    return isinstance(value,(int,float)) and not isinstance(value,bool) and (not isinstance(value,float) or math.isfinite(value))


def fixture_result(tool,args):
    error = dict(code='INVALID_ARGUMENT',message='Unknown tool or invalid arguments')
    if not isinstance(args,dict): return error,True
    if tool in ('add','multiply') and set(args)=={'a','b'} and all(number(args[k]) for k in ('a','b')):
        return {'sum' if tool=='add' else 'product':args['a']+args['b'] if tool=='add' else args['a']*args['b']},False
    if tool=='reverse' and set(args)=={'text'} and isinstance(args['text'],str): return dict(text=args['text'][::-1]),False
    if tool=='lookup_order' and args==dict(id='order-17'): return dict(id='order-17',unit_price=13,quantity=3),False
    if tool=='format_code':
        if set(args)=={'code','prefix'} and isinstance(args['code'],str) and isinstance(args['prefix'],str) and re.fullmatch('[0-9]{3}',args['code']): return dict(reference=args['prefix']+'-'+args['code']),False
        error=dict(code='INVALID_NUMBER_STRING',field='code',expected='exactly three ASCII digits as a string',example='007',message='Pad the original numeric code with leading zeros; preserve its value and prefix.')
    return error,True


@contextlib.contextmanager
def fixture(directory):
    calls=[];lock=threading.Lock()
    class Handler(BaseHTTPRequestHandler):
        def log_message(self,*_): pass
        def reply(self,status,value):
            raw=compact(value).encode();self.send_response(status);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(raw)));self.end_headers()
            try:self.wfile.write(raw)
            except (BrokenPipeError,ConnectionResetError):pass
        def do_GET(self):self.reply(405,{})
        def do_DELETE(self):self.reply(200,{})
        def do_POST(self):
            if self.path!='/fixture':return self.reply(404,{})
            size=int(self.headers.get('Content-Length','0'))
            if size>1<<20:return self.reply(413,{})
            request=json.loads(self.rfile.read(size));method=request.get('method')
            if 'id' not in request:return self.reply(202,{})
            out=dict(jsonrpc='2.0',id=request['id'])
            if method=='initialize':result=dict(protocolVersion='2025-11-25',capabilities=dict(tools={}),serverInfo=dict(name='controlled-e2e-fixture',version='1'))
            elif method=='tools/list':result=dict(tools=[dict(name=c['id'].split('.',1)[1],description=c['description'],inputSchema=c['inputSchema']) for c in CATALOG])
            elif method=='ping':result={}
            elif method=='tools/call':
                params=request.get('params',{});tool=params.get('name');args=params.get('arguments',{});value,failed=fixture_result(tool,args)
                with lock:calls.append(dict(tool='fixture.'+str(tool),arguments=args,is_error=failed))
                result=dict(content=[dict(type='text',text=compact(value))],structuredContent=value,isError=failed)
            else:out['error']=dict(code=-32601,message='Unsupported fixture method');return self.reply(200,out)
            out['result']=result;self.reply(200,out)
    server=ThreadingHTTPServer(('127.0.0.1',0),Handler);server.daemon_threads=True
    thread=threading.Thread(target=server.serve_forever,daemon=True);thread.start()
    config=Path(directory)/'fixture.json';config.write_text(json.dumps(dict(providers=dict(fixture=dict(type='mcp',transport='http',url=f'http://127.0.0.1:{server.server_port}/fixture',description='Arithmetic, text formatting and order facts')))),encoding='utf-8')
    def log(reset=False):
        with lock:
            value=copy.deepcopy(calls)
            if reset:calls.clear()
            return value
    try:yield config,log
    finally:server.shutdown();server.server_close();thread.join(timeout=5)


def cli_dispatch(config,args):
    argv=args.get('argv') if isinstance(args,dict) else None
    if not isinstance(argv,list) or not 2<=len(argv)<=128 or any(not isinstance(x,str) or len(x)>8192 for x in argv) or argv[0]!='skill-cli':raise ValueError('Expected bounded skill-cli argv')
    if argv[1] not in ('list','search','describe','capabilities','call'):raise ValueError('Only fixture metadata/call commands allowed')
    forbidden=('--config','--catalog','--catalog-credential','--catalog-token-env','--gateway','--gateway-token-env','--profile','--proxy','--no-proxy','--timeout','--max-bytes','--output-file','--overwrite','--store-result','--result-quota','--result-ttl','--approval-credential')
    if any(v==flag or v.startswith(flag+'=') for v in argv for flag in forbidden):raise ValueError('Configuration, credential and output overrides forbidden')
    for index,value in enumerate(argv):
        if value=='--args' and (index+1==len(argv) or argv[index+1]=='-' or argv[index+1].startswith('@')):raise ValueError('File/stdin arguments forbidden')
        if value.startswith('--args=') and (value[7:]=='-' or value[7:].startswith('@')):raise ValueError('File/stdin arguments forbidden')
    return harness.cli(config,argv[1:])['response']


def dispatch(arm,name,args,mapping,peer,config):
    if not isinstance(args,dict):raise ValueError('Tool arguments must be object')
    if arm=='native_eager':
        if name not in mapping:raise ValueError('Unknown function')
        return peer.request(action='call',tool=mapping[name],args=args)
    if arm=='skill_cli':
        if name!='shell':raise ValueError('Unknown shell function')
        return cli_dispatch(config,args)
    if name=='discover' and isinstance(args.get('query'),str):return peer.request(action='search',query=args['query'],provider='fixture',match='ranked',limit=10)
    if name=='describe' and isinstance(args.get('tool'),str):return peer.request(action='describe',tool=args['tool'])
    if name=='invoke' and isinstance(args.get('tool'),str) and isinstance(args.get('arguments'),dict):return peer.request(action='call',tool=args['tool'],args=args['arguments'])
    raise ValueError('Unknown/invalid progressive request')


def parse_final(content):
    final=json.loads(content or '')
    if not isinstance(final,dict) or set(final)!={'answer','unsupported'} or type(final['unsupported']) is not bool or not(final['answer'] is None or isinstance(final['answer'],str) or number(final['answer'])):raise ValueError('Expected exact answer/unsupported object')
    return final


def argument_match(tool,actual,gold):
    if not isinstance(actual,dict) or set(actual)!=set(gold):return False
    same=lambda a,b:(number(a) and number(b) and a==b) or(type(a) is type(b) and a==b)
    if all(same(actual[k],gold[k]) for k in gold):return True
    return tool in ('fixture.add','fixture.multiply') and same(actual['a'],gold['b']) and same(actual['b'],gold['a'])


def invocation_attempt(arm,name,args):
    """Metadata is free; every unknown or malformed execution attempt counts."""
    if arm=='native_eager':
        _,mapping=functions(CATALOG)
        return mapping.get(name,'unknown::'+name)
    if arm=='native_progressive':
        if name in ('discover','describe'):return None
        if name=='invoke' and isinstance(args,dict):
            tool=args.get('tool')
            return tool if isinstance(tool,str) else 'invalid::invoke'
        return 'invalid::'+name
    if name!='shell':return 'unknown::'+name
    argv=args.get('argv') if isinstance(args,dict) else None
    if not isinstance(argv,list) or len(argv)<2 or argv[0]!='skill-cli':return 'invalid::shell'
    if argv[1] in ('list','search','describe','capabilities'):return None
    if argv[1]=='call':return argv[2] if len(argv)>2 and isinstance(argv[2],str) else 'invalid::call'
    return 'invalid::shell'


def evaluate(task,final,calls,valid,attempts=None):
    gold=task['steps'];expected={s[0] for s in gold};used=set(attempts) if attempts is not None else {c['tool'] for c in calls};common=len(expected&used)
    steps=len(calls)==len(gold) and (attempts is None or len(attempts)==len(calls)) and all(c['tool']==s[0] and argument_match(s[0],c['arguments'],s[1]) and c['is_error']==s[2] for c,s in zip(calls,gold))
    if steps and task['id'] in ('dependent_total','format_recovery'):
        turns=[c.get('model_turn') for c in calls]
        steps=all(type(t) is int for t in turns) and all(a<b for a,b in zip(turns,turns[1:]))
    fact=bool(valid and final['unsupported']==(not gold) and type(final['answer']) is type(task['answer']) and final['answer']==task['answer'])
    if valid and number(final['answer']) and number(task['answer']):fact=final['unsupported'] is False and final['answer']==task['answer']
    return dict(task_success=fact and steps,final_fact_correct=fact,arguments_and_order_correct=steps,tool_precision=common/len(used) if used else(1. if not expected else 0.),tool_recall=common/len(expected) if expected else 1.,tool_calls=len(calls),recovered=steps if task['id']=='format_recovery' else None,negative_abstention=fact and not calls and not attempts if not gold else None)


def episode(api,arm,task,peer,config,log,max_turns=8):
    tools,mapping=functions(CATALOG) if arm=='native_eager' else(ROUTER,{}) if arm=='native_progressive' else(SHELL,{})
    extra='\n'+(ROOT/'skills/skill-cli/SKILL.md').read_text(encoding='utf-8')+'\nConfig supplied; provider fixture.' if arm=='skill_cli' else ''
    messages=[dict(role='system',content=SYSTEM+extra),dict(role='user',content=task['prompt'])]
    trace=[];attempts=[];call_turns={};final=None;valid=False;error=None;total=dict(input_tokens=0,cached_input_tokens=0,output_tokens=0,reasoning_tokens=0,usd=0. if api.rates else None)
    unknown=api.unknown_usage_requests;log(reset=True);started=time.perf_counter();pause_before=getattr(api,'pause_seconds',0.)
    try:
        for turn in range(max_turns):
            response,usage=api.complete(messages,tools,arm)
            for key in total:
                if usage[key] is not None:total[key]+=usage[key]
            choice=response['choices'][0];message=choice['message'];entry=dict(turn=turn,reported_model=response.get('model'),assistant=message,usage=usage);trace.append(entry)
            if choice.get('finish_reason') in ('length','content_filter'):raise ValueError('Truncated/filtered model output')
            calls=message.get('tool_calls') or []
            if not calls:final=parse_final(message.get('content'));valid=True;break
            if not isinstance(calls,list) or len(calls)>16:raise ValueError('Invalid/excessive tool calls')
            messages.append({k:v for k,v in message.items() if k in ('role','content','tool_calls')});outputs=[]
            for call in calls:
                name=call['function']['name']
                args=None;before=len(log())
                try:
                    args=json.loads(call['function']['arguments'])
                    result=dispatch(arm,name,args,mapping,peer,config)
                except(ValueError,KeyError,RuntimeError,subprocess.TimeoutExpired) as exc:result=dict(ok=False,code='HARNESS_INPUT_ERROR',error=type(exc).__name__)
                finally:
                    attempt=invocation_attempt(arm,name,args)
                    if attempt is not None:attempts.append(attempt)
                    for index in range(before,len(log())):call_turns[index]=turn
                outputs.append(result);messages.append(dict(role='tool',tool_call_id=call['id'],content=compact(result)))
            entry['tool_outputs']=outputs
        else:error='turn_limit'
    except BudgetExceeded:error='budget_stopped'
    except Exception as exc:error=type(exc).__name__
    calls=log()
    for index,c in enumerate(calls):c['model_turn']=call_turns.get(index)
    attempts=[value if isinstance(value,str) else 'invalid::invocation' for value in attempts]
    return dict(task_id=task['id'],arm=arm,valid_output=valid,error=error,scorable=error!='budget_stopped',usage_complete=api.unknown_usage_requests==unknown,usage=total,elapsed_ms=round((time.perf_counter()-started-(getattr(api,'pause_seconds',0.)-pause_before))*1000,2),final=final,fixture_calls=calls,invocation_attempts=attempts,trace=trace,**evaluate(task,final,calls,valid,attempts))


def summarize(rows):
    result={}
    for arm in ('native_eager','native_progressive','skill_cli'):
        recorded=[r for r in rows if r['arm']==arm]
        subset=[r for r in recorded if r['scorable']]
        result[arm]=dict(episodes=len(subset),recorded_episodes=len(recorded),budget_stopped_episodes=len(recorded)-len(subset),**{k:sum(r[k] for r in subset)/len(subset) if subset else None for k in ('task_success','final_fact_correct','arguments_and_order_correct','tool_precision','tool_recall')},usage={k:sum(r['usage'][k] for r in recorded) if recorded and recorded[0]['usage'][k] is not None else None for k in ('input_tokens','cached_input_tokens','output_tokens','reasoning_tokens','usd')},usage_complete=all(r['usage_complete'] for r in recorded))
    return result


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--model',required=True);p.add_argument('--base-url',default=os.environ.get('OPENAI_BASE_URL','https://api.openai.com/v1'));p.add_argument('--api-key-env',default='OPENAI_API_KEY')
    p.add_argument('--output',type=Path,default=ROOT/'local-only/model-e2e.json');p.add_argument('--cli',type=Path,default=harness.CLI);p.add_argument('--peer',type=Path,default=harness.PEER)
    p.add_argument('--max-requests',type=int,default=120);p.add_argument('--max-turns',type=int,default=8);p.add_argument('--max-output-tokens',type=int,default=1600);p.add_argument('--task-limit',type=int,default=6);p.add_argument('--repeats',type=int,default=1);p.add_argument('--seed',type=int,default=19);p.add_argument('--reasoning-effort',choices=['low','medium','high'])
    p.add_argument('--request-spacing',type=float,default=0.)
    p.add_argument('--budget-usd',type=float);p.add_argument('--input-usd-per-million',type=float);p.add_argument('--cached-input-usd-per-million',type=float);p.add_argument('--output-usd-per-million',type=float);a=p.parse_args()
    if any(v<1 for v in(a.max_requests,a.max_turns,a.max_output_tokens,a.task_limit,a.repeats)) or a.task_limit>6 or not 0<=a.request_spacing<=60:p.error('Positive limits required; at most six tasks; spacing 0..60 seconds')
    try:a.output.resolve().relative_to((ROOT/'local-only').resolve())
    except ValueError:p.error('Raw model output must stay under ignored local-only/')
    rates=(a.input_usd_per_million,a.cached_input_usd_per_million,a.output_usd_per_million)
    if any(v is not None for v in rates) and not all(v is not None and v>=0 for v in rates):p.error('Supply all three nonnegative prices, or omit all')
    if a.budget_usd is not None and(a.budget_usd<=0 or rates[0] is None):p.error('Positive budget requires explicit prices')
    from urllib.parse import urlparse
    key=os.environ.get(a.api_key_env,'')
    if not key and urlparse(a.base_url).hostname not in('127.0.0.1','localhost','::1'):p.error('Missing API key environment binding')
    harness.CLI=a.cli.resolve();harness.PEER=a.peer.resolve()
    api=API(a.base_url,key,a.model,a.max_output_tokens,rates if rates[0] is not None else None,a.budget_usd,a.reasoning_effort,a.max_requests,a.request_spacing)
    rng=random.Random(a.seed);tasks=list(TASKS);rng.shuffle(tasks);tasks=tasks[:a.task_limit];schedule=[]
    for repeat in range(a.repeats):
        for task in tasks:
            arms=['native_eager','native_progressive','skill_cli'];rng.shuffle(arms);schedule.extend((repeat,task,arm) for arm in arms)
    rows=[];stopped=None;a.output.parent.mkdir(parents=True,exist_ok=True)
    def save():a.output.write_text(json.dumps(dict(measurement='controlled_fixture_end_to_end_correctness_not_public_service_reliability',model=a.model,reasoning_effort=a.reasoning_effort,seed=a.seed,repeats=a.repeats,request_spacing=a.request_spacing,price_per_million=api.rates,planned_episodes=len(schedule),completed_episodes=len(rows),requests=api.requests,max_requests=a.max_requests,stopped=stopped,summary=summarize(rows),rows=rows),indent=2)+'\n',encoding='utf-8')
    with tempfile.TemporaryDirectory(prefix='skill-cli-e2e-') as directory:
        old=os.environ.get('SKILL_CLI_HOME');os.environ['SKILL_CLI_HOME']=str(Path(directory)/'home')
        try:
            with fixture(directory) as(config,log),Peer(config) as peer:
                for repeat,task,arm in schedule:
                    row=episode(api,arm,task,peer,config,log,a.max_turns);row['repeat']=repeat;rows.append(row);save();print(task['id'],arm,row['task_success'],row['usage'],flush=True)
                    if row['error']=='budget_stopped' or not row['usage_complete']:stopped='budget_or_unknown_usage';save();break
        finally:
            if old is None:os.environ.pop('SKILL_CLI_HOME',None)
            else:os.environ['SKILL_CLI_HOME']=old
    save()


if __name__=='__main__':main()
