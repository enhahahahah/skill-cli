"""Optional compiled-binary smoke test. Build skill-cli and demo-server into bin first."""
import json
import os
import pathlib
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.request

ROOT=pathlib.Path(__file__).resolve().parent.parent
SUFFIX='.exe' if os.name=='nt' else ''
CLI=ROOT/'bin'/('skill-cli'+SUFFIX)
DEMO=ROOT/'bin'/('demo-server'+SUFFIX)

def port():
    with socket.socket() as s:
        s.bind(('127.0.0.1',0))
        return s.getsockname()[1]

def wait_ready(url,headers=None):
    for _ in range(100):
        try:
            data=None if headers is None else b'{"action":"list"}'
            with urllib.request.urlopen(urllib.request.Request(url,data=data,headers=headers or {}),timeout=.2) as r:
                if r.status==200:
                    return
        except (OSError,TimeoutError):
            time.sleep(.05)
    raise RuntimeError('server did not become ready: '+url)

def main():
    flags={'creationflags':subprocess.CREATE_NO_WINDOW} if os.name=='nt' else {}
    with tempfile.TemporaryDirectory(prefix='skill-cli-smoke-') as tmp:
        tmp=pathlib.Path(tmp);base='http://127.0.0.1:'+str(port());gateway='http://127.0.0.1:'+str(port())
        config={'providers':{
            'demo':{'type':'mcp','transport':'http','url':base+'/mcp','allow':['add','echo','fail','search_issues','number_string'],'description':'Demo arithmetic and echo'},
            'legacy':{'type':'mcp','transport':'sse','url':base+'/sse'},
            'stdio':{'type':'mcp','transport':'stdio','command':[str(DEMO)]},
            'pets':{'type':'openapi','spec':str(ROOT/'examples/petstore.yaml'),'url':base},
            'rest':{'type':'http','url':base},
            'issues':{'type':'openapi','spec':str(ROOT/'examples/issues-api.json'),'url':base},
        }}
        path=tmp/'config.json';path.write_text(json.dumps(config),encoding='utf-8')
        env=dict(os.environ,SKILL_CLI_GATEWAY_TOKEN=secrets.token_urlsafe(32),SKILL_CLI_HOME=str(tmp/'home'))
        server=subprocess.Popen([str(DEMO),'--listen',base.removeprefix('http://')],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,**flags)
        service=None;rows=[]
        try:
            wait_ready(base+'/pets/42')
            def run(case,args,want=0,stdin=None):
                start=time.perf_counter();p=subprocess.run([str(CLI)]+args,input=stdin,text=True,encoding='utf-8',capture_output=True,timeout=20,env=env,**flags)
                output=json.loads(p.stdout)
                assert p.returncode==want,(case,p.returncode,p.stdout,p.stderr)
                assert output['ok']==(want==0),(case,output)
                if want!=0:assert output.get('code') and output.get('hint'),(case,output)
                rows.append(dict(case=case,exit_code=p.returncode,elapsed_ms=round(1000*(time.perf_counter()-start),2),output=output))
                return output
            common=['--config',str(path)]
            run('list',common+['list'])
            run('version_command',['version'])
            run('config_validate',['config','validate',str(path)])
            snapshot=tmp/'snapshot.json'
            run('config_export',['--config',str(path),'--out',str(snapshot)])
            run('snapshot_list',['--config',str(snapshot),'list'])
            imported=tmp/'imported.json'
            run('import_mcp',['import',base+'/mcp','--type','mcp','--name','live','--out',str(imported)])
            simple=run('imported_mcp_call',['--config',str(imported),'call','live.add','a=2','b=3'])
            assert simple['data']['structuredContent']['sum']==5
            run('import_openapi',['import',str(ROOT/'examples/petstore.yaml'),'--name','api','--url',base,'--out',str(imported)])
            run('imported_openapi_call',['--config',str(imported),'call','api.getPet','--string','id=42'])
            run('discover',common+['list','demo'])
            all_tools=run('all_tools_pretty',common+['--pretty','list','--tools','--limit','0'])
            assert any(t['id']=='demo.number_string' for t in all_tools['data'])
            run('list_tools_rejects_provider',common+['list','demo','--tools'],want=1)
            run('search',common+['search','add','--provider','demo'])
            limited=run('bounded_search',common+['search','','--provider','demo','--limit','2'])
            assert len(limited['data'])==2
            run('describe',common+['describe','demo.add'])
            routed=run('provider_routing',common+['search','arithmetic','--providers'])
            assert routed['data'][0]['name']=='demo' and 'id' not in routed['data'][0]
            run('list_refresh',common+['list','demo','--refresh'])
            run('describe_refresh',common+['describe','demo.add','--refresh'])
            planned=run('mcp_plan',common+['call','--dry-run','demo.add','--args',json.dumps({'a':2,'b':3})])
            assert planned['data']['valid'] and not planned['data']['invoked']
            run('guarded_mcp_call',common+['call','demo.add','--args',json.dumps({'a':2,'b':3}),'--expect-contract',planned['data']['contractHash']])
            mismatch=run('mismatched_contract_stops_call',common+['call','demo.add','--args',json.dumps({'a':2,'b':3}),'--expect-contract','sha256:'+'0'*64],want=1)
            assert mismatch['code']=='CONTRACT_CHANGED'
            planned=run('openapi_plan',common+['call','--dry-run','pets.getPet','--args',json.dumps({'id':'42'})])
            run('guarded_openapi_call',common+['call','pets.getPet','--args',json.dumps({'id':'42'}),'--expect-contract',planned['data']['contractHash']])
            run('plan_rejects_invalid_args',common+['call','--dry-run','demo.add','--args','{}'],want=1)
            run('invalid_discovery_concurrency',common+['--discovery-concurrency','0','list'],want=1)
            run('invalid_catalog_ttl',common+['--catalog-ttl=-1s','list'],want=1)
            run('provider_search_mode_conflict',common+['search','demo','--providers','--best-effort'],want=1)
            validated=run('mcp_dry_run',common+['call','demo.add','--dry-run','--args',json.dumps({'a':2,'b':3})])
            assert validated['data']['valid'] and not validated['data']['invoked']
            run('mcp_dry_run_invalid',common+['call','demo.add','--dry-run','--args',json.dumps({'a':'bad','b':3})],want=1)
            validated=run('openapi_dry_run',common+['call','pets.getPet','--dry-run','--args',json.dumps({'id':'42'})])
            assert validated['data']['valid'] and not validated['data']['invoked']
            best=run('complete_best_effort_search',common+['search','add','--provider','demo','--best-effort'])
            assert best['data']['complete'] and not best['data']['failures']
            partial=dict(config,providers=dict(config['providers']))
            missing='SKILL_CLI_SMOKE_DELIBERATELY_MISSING';env.pop(missing,None)
            private={'type':'mcp','transport':'http','url':base+'/mcp','headers':{'Authorization':'Bearer ${'+missing+'}'}}
            partial['providers']['private']=private
            partial_path=tmp/'partial.json';partial_path.write_text(json.dumps(partial),encoding='utf-8')
            best=run('partial_best_effort_search',['--config',str(partial_path),'search','add','--best-effort'])
            assert not best['data']['complete'] and best['data']['items'] and best['data']['failures'][0]['code']=='AUTH_FAILED'
            run('default_search_still_reports_failure',['--config',str(partial_path),'search','add'],want=1)
            partial_path.write_text(json.dumps({'providers':{'private':private}}),encoding='utf-8')
            best=run('all_failed_best_effort_search',['--config',str(partial_path),'search','add','--best-effort'],want=1)
            assert not best['data']['complete'] and not best['data']['items']
            for provider in ['demo','legacy','stdio']:
                data=run(provider+'_call',common+['call',provider+'.add','--args',json.dumps({'a':2,'b':3})])
                assert data['data']['structuredContent']['sum']==5
                simple=run(provider+'_simple_call',common+['call',provider+'.add','a=2','b=3'])
                assert simple['data']['structuredContent']['sum']==5
            simple_plan=run('simple_plan',common+['call','--dry-run','demo.add','a=2','b=3'])
            run('simple_guarded_call',common+['call','demo.add','a=2','b=3','--expect-contract',simple_plan['data']['contractHash']])
            run('simple_dry_run',common+['call','demo.add','a=2','b=3','--dry-run'])
            number=run('simple_literal_string',common+['call','demo.number_string','--string','value=1234'])
            assert number['data']['structuredContent']['value']=='1234'
            pet=run('simple_openapi_string_id',common+['call','pets.getPet','--string','id=42','verbose=true'])
            assert pet['data']['body']['id']=='42'
            run('simple_mode_conflict',common+['call','demo.add','a=2','--args','{}'],want=1)
            run('simple_duplicate_rejected',common+['call','demo.add','a=2','a=3'],want=1)
            run('nested_stdin',common+['call','demo.echo','--args','-'],stdin=json.dumps({'message':'hello','payload':{'items':[1,True,None]}}))
            run('tool_error',common+['call','demo.fail'],want=1)
            error=run('number_string_format_error',common+['--pretty','call','demo.number_string','--args',json.dumps({'value':'1,234'})],want=1)
            assert error['code']=='TOOL_ERROR'
            detail=error['data']['structuredContent']['error']
            assert detail['code']=='INVALID_NUMBER_STRING' and detail['field']=='value' and not detail['sideEffects']
            # This is a deterministic harness correction using the known input,
            # not a measured LLM decision or an automatic CLI retry.
            fixed=run('number_string_corrected',common+['call','demo.number_string','--args',json.dumps({'value':'1234'})])
            assert fixed['data']['structuredContent']=={'value':'1234','accepted':True}
            run('number_string_wrong_json_type',common+['call','demo.number_string','--args',json.dumps({'value':1234})],want=1)
            run('number_string_rejects_decimal',common+['call','demo.number_string','--args',json.dumps({'value':'1.2'})],want=1)
            run('invalid_input',common+['call','demo.add','--args','{"a":"bad"}'],want=1)
            run('openapi_call',common+['call','pets.getPet','--args',json.dumps({'id':'42','verbose':True})])
            run('raw_http',common+['call','rest','/pets/42'])
            mcp_issues=run('issue_search_mcp',common+['call','demo.search_issues','--args',json.dumps({'query':'登录 login','limit':2})])
            api_issues=run('issue_search_openapi',common+['call','issues.searchIssues','--args',json.dumps({'query':'登录 login','limit':2})])
            assert mcp_issues['data']['structuredContent']==api_issues['data']['body']
            http_args=['call','rest','/echo?tag=a+b&tag=x%26y','-X','POST','-H','X-Mode: safe','--json','@-']
            raw=run('http_query_header_array',common+http_args,stdin='[9007199254740993,true,null]')
            assert raw['data']['body']['body']==[9007199254740993,True,None]
            assert raw['data']['body']['query']['tag']==['a b','x&y']
            assert raw['data']['body']['mode']=='safe'
            null=run('http_null',common+['call','rest','/echo','--json','null'])
            assert null['data']['body']['body'] is None
            run('http_credential_override',common+['call','rest','/pets/42','-H','Authorization: example'],want=1)
            run('unknown_provider',common+['list','missing'],want=1)
            service=subprocess.Popen([str(CLI),'--config',str(path),'--catalog-ttl','30s','serve','--listen',gateway.removeprefix('http://')],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,**flags)
            wait_ready(gateway+'/v1/invoke',{'Authorization':'Bearer '+env['SKILL_CLI_GATEWAY_TOKEN']})
            thin=['--gateway',gateway,'--config',str(tmp/'absent.json')]
            run('thin_gateway_list',thin+['list'])
            simple=run('gateway_simple_call',thin+['call','demo.add','a=2','b=3'])
            assert simple['data']['structuredContent']['sum']==5
            tools=run('gateway_all_tools',thin+['--pretty','list','--tools'])
            assert any(t['id']=='demo.number_string' for t in tools['data'])
            run('gateway_number_string_error',thin+['call','demo.number_string','--args',json.dumps({'value':'1,234'})],want=1)
            run('gateway_provider_routing',thin+['search','arithmetic','--providers'])
            planned=run('gateway_plan',thin+['call','--dry-run','demo.add','--args',json.dumps({'a':2,'b':3})])
            run('gateway_guarded_call',thin+['call','demo.add','--args',json.dumps({'a':2,'b':3}),'--expect-contract',planned['data']['contractHash']])
            run('gateway_catalog_refresh',thin+['search','add','--provider','demo','--refresh'])
            for i in range(3):
                run('gateway_call_'+str(i),thin+['call','demo.add','--args',json.dumps({'a':2,'b':3})])
            run('gateway_allowlist',thin+['call','demo.denied'],want=1)
            raw=run('gateway_http_options',thin+http_args,stdin='[9007199254740993,true,null]')
            assert raw['data']['body']['body']==[9007199254740993,True,None]
            assert len(run('gateway_search_limit',thin+['search','','--provider','demo','--limit','2'])['data'])==2
            validated=run('gateway_dry_run',thin+['call','demo.add','--dry-run','--args',json.dumps({'a':2,'b':3})])
            assert validated['data']['valid'] and not validated['data']['invoked']
            best=run('gateway_best_effort_search',thin+['search','add','--provider','demo','--best-effort'])
            assert best['data']['complete'] and not best['data']['failures']
            destination=ROOT/'docs/research/skill-cli-smoke.json';destination.parent.mkdir(parents=True,exist_ok=True)
            destination.write_text(json.dumps(rows,indent=2),encoding='utf-8')
            print(str(len(rows))+' compiled CLI smoke cases passed')
        finally:
            for process in [service,server]:
                if process is not None:
                    process.terminate()
                    try:
                        process.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        process.kill();process.wait()

if __name__=='__main__':
    main()
