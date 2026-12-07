"""Compiled CLI credential checks against a local HTTP fixture.

No provider account or real user secret is read. --keyring additionally creates,
rotates and deletes one randomly named synthetic item in the secret store. The
file store is the default; set SKILL_CLI_SECRET_STORE=keyring to test the OS keyring.
"""
import argparse
import json
import os
import pathlib
import secrets
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer

from keychain_fixture import add_keychain_argument,keychain_from_argv

ROOT=pathlib.Path(__file__).resolve().parent.parent
CLI=ROOT/'bin'/('skill-cli.exe' if os.name=='nt' else 'skill-cli')
FLAGS={'creationflags':subprocess.CREATE_NO_WINDOW} if os.name=='nt' else {}

def main():
    parser=argparse.ArgumentParser();parser.add_argument('--keyring',action='store_true',help='Store one disposable synthetic item in the secret store and use it');add_keychain_argument(parser);args=parser.parse_args()
    alias='smoke-'+secrets.token_hex(12);initial='synthetic-'+secrets.token_urlsafe(24);rotated='synthetic-'+secrets.token_urlsafe(24)
    env=dict(os.environ,SKILL_CLI_SMOKE_SECRET=initial);expected=[initial];calls=[];cases=[]
    class Handler(BaseHTTPRequestHandler):
        def log_message(self,*_):pass
        def do_GET(self):
            authorized=self.headers.get('Authorization')=='Bearer '+expected[0]
            calls.append(authorized)
            payload=json.dumps({'authorized':authorized}).encode()
            self.send_response(200 if authorized else 401);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(payload)));self.end_headers();self.wfile.write(payload)
    server=ThreadingHTTPServer(('127.0.0.1',0),Handler);server.daemon_threads=True
    thread=threading.Thread(target=server.serve_forever,daemon=True);thread.start()
    created=False
    def run(case,argv,stdin=None,want=0,expected_code=None):
        p=subprocess.run([str(CLI)]+argv,input=stdin,capture_output=True,text=True,encoding='utf-8',timeout=20,env=env,**FLAGS)
        assert initial not in p.stdout+p.stderr and rotated not in p.stdout+p.stderr,'Credential value appeared in CLI output'
        output=json.loads(p.stdout)
        assert p.returncode==want and output['ok']==(want==0),case+' returned an unexpected status'
        if expected_code:assert output.get('code')==expected_code,case+' returned an unexpected error code'
        cases.append(case);return output
    try:
        with tempfile.TemporaryDirectory(prefix='skill-cli-credentials-') as temp:
            env.update(SKILL_CLI_HOME=temp,SKILL_CLI_CACHE_DIR=temp)
            cfg=pathlib.Path(temp)/'providers.json'
            source={'source':'keyring'} if args.keyring else {'source':'env','env':'SKILL_CLI_SMOKE_SECRET'}
            cfg.write_text(json.dumps({'credentials':{alias:source},'providers':{'fixture':{'type':'http','url':'http://127.0.0.1:'+str(server.server_port),'headers':{'Authorization':'Bearer ${keyring:'+alias+'}' if args.keyring else 'Bearer ${SKILL_CLI_SMOKE_SECRET}'}}}}),encoding='utf-8')
            common=['--config',str(cfg)]
            if args.keyring:
                run('store', ['auth','set',alias,'--from-env','SKILL_CLI_SMOKE_SECRET']);created=True
            run('status',common+['auth','status',alias,'--check'])
            run('authenticated_request',common+['call','fixture','/check'])
            if args.keyring:run('prevent_accidental_overwrite',['auth','set',alias,'--from-env','SKILL_CLI_SMOKE_SECRET'],want=1,expected_code='CREDENTIAL_EXISTS')
            env['SKILL_CLI_SMOKE_SECRET']=rotated;expected[0]=rotated
            if args.keyring:run('rotate',['auth','set',alias,'--from-env','SKILL_CLI_SMOKE_SECRET','--replace'])
            run('request_after_rotation',common+['call','fixture','/check'])
            if args.keyring:
                run('delete',['auth','delete',alias]);created=False
                missing='CREDENTIAL_NOT_FOUND'
            else:
                del env['SKILL_CLI_SMOKE_SECRET'];missing='AUTH_FAILED'
            before=len(calls)
            run('missing_source_stops_before_network',common+['call','fixture','/check'],want=1,expected_code=missing)
            assert len(calls)==before,'Missing credentials reached the provider'
            run('missing_source_status',common+['auth','status',alias,'--check'],want=1,expected_code='AUTH_FAILED')
            assert calls==[True,True],'Unexpected request replay or failed authorization'
    finally:
        if created:
            result=subprocess.run([str(CLI),'auth','delete',alias],capture_output=True,text=True,encoding='utf-8',timeout=20,env=env,**FLAGS)
            if result.returncode:raise RuntimeError('Disposable keyring item cleanup failed: '+alias)
        server.shutdown();server.server_close();thread.join(timeout=2)
    print(json.dumps({'ok':True,'backend':('OS keyring' if os.environ.get('SKILL_CLI_SECRET_STORE','').lower()=='keyring' else 'file store') if args.keyring else 'environment','cases':cases,'provider_requests':len(calls),'secrets_in_output':False,'temporary_keyring_item_removed':True if args.keyring else None}))

if __name__=='__main__':
    with keychain_from_argv(sys.argv[1:]):main()
