"""Controlled discovery benchmark; frozen public metadata, no upstream calls.
Injected delay is only a fixture condition, not measured public network latency.
"""
import argparse
import contextlib
import hashlib
import json
import os
import pathlib
import platform
import secrets
import socket
import statistics
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import tiktoken

from harness import BENCH,ROOT,CLI,CREATE_FLAGS,Peer,ReplayMetrics,cli,compact,replay

def free_port():
    with socket.socket() as listener:listener.bind(('127.0.0.1',0));return listener.getsockname()[1]

@contextlib.contextmanager
def gateway(config,parallel,ttl):
    endpoint='http://127.0.0.1:'+str(free_port());token=secrets.token_urlsafe(32)
    old=os.environ.get('SKILL_CLI_GATEWAY_TOKEN');os.environ['SKILL_CLI_GATEWAY_TOKEN']=token
    process=subprocess.Popen([str(CLI),'--config',str(config),'--discovery-concurrency',str(parallel),'--catalog-ttl',ttl,'serve','--listen',endpoint.removeprefix('http://')],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,**CREATE_FLAGS)
    try:
        ready=False
        for _ in range(100):
            if process.poll() is not None:raise RuntimeError('gateway exited during startup')
            try:
                request=urllib.request.Request(endpoint+'/v1/invoke',data=b'{"action":"list"}',headers={'Authorization':'Bearer '+token,'Content-Type':'application/json'})
                with urllib.request.urlopen(request,timeout=.3) as response:ready=response.status==200
                if ready:break
            except (OSError,urllib.error.URLError):time.sleep(.03)
        if not ready:raise RuntimeError('gateway did not start')
        yield endpoint
    finally:
        process.terminate()
        try:process.wait(timeout=5)
        except subprocess.TimeoutExpired:process.kill();process.wait()
        if old is None:os.environ.pop('SKILL_CLI_GATEWAY_TOKEN',None)
        else:os.environ['SKILL_CLI_GATEWAY_TOKEN']=old

def list_count(metrics):return metrics.snapshot()['methods'].get('tools/list',0)
def percentile(values,fraction):return sorted(values)[int(fraction*(len(values)-1))]

def run(snapshot,output,delay_ms,repeats):
    modes=[('direct_serial',1,'0s',False),('direct_parallel',4,'0s',False),('gateway_live_serial',1,'0s',True),('gateway_live_parallel',4,'0s',True),('gateway_cached_parallel',4,'60s',True)]
    rows=[];expected=None;tokenizer=tiktoken.get_encoding('o200k_base');query='documentation';providers=len(snapshot['catalogs'])
    with tempfile.TemporaryDirectory(prefix='skill-cli-discovery-bench-') as temp:
        for name,parallel,ttl,persistent in modes:
            metrics=ReplayMetrics()
            with replay(snapshot,temp,delay_ms=delay_ms,metrics=metrics) as config:
                service=gateway(config,parallel,ttl) if persistent else contextlib.nullcontext(None)
                with service as endpoint:
                    samples=[];rpc_counts=[];tokens=[]
                    for i in range(repeats+1):
                        before=list_count(metrics);started=time.perf_counter()
                        args=['search',query,'--limit','3']
                        if not endpoint:args=['--discovery-concurrency',str(parallel)]+args
                        result=cli(config,args,gateway=endpoint);elapsed=1000*(time.perf_counter()-started)
                        if not result['response']['ok']:raise RuntimeError('discovery failed in '+name)
                        ids=[c['id'] for c in result['response']['data']]
                        if expected is None:expected=ids
                        if ids!=expected:raise RuntimeError('retrieval order changed in '+name)
                        samples.append(elapsed);rpc_counts.append(list_count(metrics)-before);tokens.append(len(tokenizer.encode(compact(result['response']))))
                    expected_counts=[providers]+([0]*repeats if ttl!='0s' else [providers]*repeats)
                    if rpc_counts!=expected_counts:raise RuntimeError('unexpected upstream work in '+name+': '+str(rpc_counts))
                    row=dict(mode=name,parallelism=parallel,catalog_ttl=ttl,persistent_sessions=persistent,first_ms=round(samples[0],3),repeat_p50_ms=round(statistics.median(samples[1:]),3),repeat_p95_ms=round(percentile(samples[1:],.95),3),samples_ms=[round(v,3) for v in samples],tools_list_per_request=rpc_counts,response_tokens=tokens,selected=expected,peak_tools_list_concurrency=metrics.snapshot()['peak'])
                    if endpoint and ttl!='0s':
                        before=list_count(metrics);fresh=cli(config,['search',query,'--limit','3','--refresh'],gateway=endpoint)
                        row['refresh_tools_list_calls']=list_count(metrics)-before
                        if not fresh['response']['ok'] or row['refresh_tools_list_calls']!=providers:raise RuntimeError('refresh did not bypass cache')
                    if row['peak_tools_list_concurrency']>parallel:raise RuntimeError('discovery concurrency bound exceeded')
                    rows.append(row);print(name,row['repeat_p50_ms'],'ms',rpc_counts,flush=True)
        metrics=ReplayMetrics()
        with replay(snapshot,temp,metrics=metrics) as config:
            routed=cli(config,['search','framework','--providers','--limit','3'])
            if not routed['response']['ok'] or metrics.snapshot()['methods']:raise RuntimeError('provider routing opened a server')
            routing=dict(results=routed['response']['data'],provider_rpc_calls=0,response_tokens=len(tokenizer.encode(compact(routed['response']))))
            with Peer(config) as peer:
                native=peer.request(action='search',query=query,match='ranked',limit=3)
                if not native['ok'] or [c['id'] for c in native['data']]!=expected:raise RuntimeError('native SDK ranked selection parity failed')
    result=dict(measured_on='2026-12-01',measurement='controlled_local_discovery_not_public_network_or_LLM_performance',platform=platform.platform(),catalog_size=sum(len(v) for v in snapshot['catalogs'].values()),providers=providers,injected_tools_list_delay_ms=delay_ms,repeats_after_first=repeats,query=query,tokenizer='o200k_base',native_ranked_ids_equal=True,provider_routing=routing,rows=rows,source_sha256={p:hashlib.sha256((ROOT/p).read_bytes()).hexdigest() for p in ['internal/capability/discovery.go','internal/capability/runtime.go','benchmarks/discovery_runtime.py']},catalog_sha256=hashlib.sha256(compact(snapshot['catalogs']).encode()).hexdigest(),actual_model_usage=None,usd=None,limits='Same frozen catalog and top-3 output in all modes. Repeats include a new CLI process each time. Direct repeats are cold, without shared sessions. Gateway first request warms sessions; TTL caching is opt-in and public metadata only. Delay is artificially injected per tools/list; results are not Internet latency or a comparison to native MCP transport speed. Low-sample P95 uses an order statistic. No tool operations or model requests were run.')
    output.write_text(json.dumps(result,indent=2)+'\n',encoding='utf-8',newline='\n');return result

def main():
    parser=argparse.ArgumentParser();parser.add_argument('--snapshot',type=pathlib.Path,default=BENCH/'artifacts/catalog-10.json');parser.add_argument('--output',type=pathlib.Path,default=BENCH/'artifacts/discovery-runtime.json');parser.add_argument('--delay-ms',type=float,default=40);parser.add_argument('--repeats',type=int,default=8);args=parser.parse_args()
    if args.repeats<2 or args.delay_ms<0:parser.error('repeats >= 2 and delay >= 0 required')
    run(json.loads(args.snapshot.read_text(encoding='utf-8')),args.output,args.delay_ms,args.repeats)
if __name__=='__main__':main()
