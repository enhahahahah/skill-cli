"""Unit tests and real CLI/official-MCP-peer fixture checks; no model API used."""
import copy
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import e2e_runner as e


def message(content=None,calls=None,finish='stop'):
    return dict(choices=[dict(finish_reason=finish,message=dict(role='assistant',content=content,**({'tool_calls':calls} if calls else {})))])


def call(name,args):
    return dict(id='call_1',type='function',function=dict(name=name,arguments=json.dumps(args)))


class FakeAPI:
    rates=None
    unknown_usage_requests=0
    def __init__(self,responses,limit=100):self.responses=iter(responses);self.requests=0;self.limit=limit;self.seen=[]
    def complete(self,messages,tools,arm):
        if self.requests>=self.limit:raise e.BudgetExceeded('limit')
        self.requests+=1;self.seen.append(copy.deepcopy(messages))
        return next(self.responses),dict(input_tokens=10,cached_input_tokens=0,output_tokens=5,reasoning_tokens=0,usd=None)


class RunnerTests(unittest.TestCase):
    def test_typed_arguments_final_and_order(self):
        self.assertTrue(e.argument_match('fixture.add',dict(a=25,b=17),dict(a=17,b=25)))
        self.assertFalse(e.argument_match('fixture.add',dict(a='17',b=25),dict(a=17,b=25)))
        for text in ('not JSON','{"answer":42}','{"answer":42,"unsupported":0}','{"answer":NaN,"unsupported":false}'):
            with self.assertRaises(ValueError):e.parse_final(text)
        task=e.TASKS[4]
        calls=[dict(tool=t,arguments=a,is_error=f,model_turn=i) for i,(t,a,f) in enumerate(task['steps'])]
        final=dict(answer=39,unsupported=False)
        self.assertTrue(e.evaluate(task,final,calls,True)['task_success'])
        self.assertFalse(e.evaluate(task,final,list(reversed(calls)),True)['task_success'])
        self.assertFalse(e.evaluate(task,final,calls,True,['fixture.lookup_order','fixture.multiply','fixture.multiply'])['task_success'])

    def test_cli_cannot_read_files_or_override_sources(self):
        for argv in (['skill-cli','call','fixture.add','--args','@secret.json'],['skill-cli','call','fixture.add','--args=@secret.json'],['skill-cli','call','fixture.add','--args','-'],['skill-cli','call','fixture.add','--catalog=https://other.example/api/v1/skills'],['skill-cli','auth','login'],['skill-cli','call','fixture.add','--output-file','secret.json']):
            with self.assertRaises(ValueError):e.cli_dispatch('unused',dict(argv=argv))

    def test_truncation_and_malformed_output_never_execute(self):
        for response in (message('not JSON'),message(calls=[call('cap_0',dict(a=17,b=25))],finish='length')):
            log=lambda reset=False:[]
            api=FakeAPI([response]);peer=unittest.mock.Mock()
            row=e.episode(api,'native_eager',e.TASKS[0],peer,'unused',log)
            self.assertFalse(row['task_success']);self.assertFalse(row['valid_output']);peer.request.assert_not_called()

    def test_schema_error_is_feedback_not_success(self):
        tool_call=call('invoke',dict(tool='fixture.add',arguments=[]))
        api=FakeAPI([message(calls=[tool_call]),message('{"answer":42,"unsupported":false}')]);peer=unittest.mock.Mock()
        row=e.episode(api,'native_progressive',e.TASKS[0],peer,'unused',lambda reset=False:[])
        self.assertTrue(row['valid_output']);self.assertFalse(row['task_success']);peer.request.assert_not_called()
        self.assertEqual(api.seen[1][-1]['role'],'tool')
        self.assertIn('HARNESS_INPUT_ERROR',api.seen[1][-1]['content'])

    def test_malformed_tool_id_does_not_crash_scoring(self):
        api=FakeAPI([message(calls=[call('invoke',dict(tool=['bad'],arguments={}))]),message('{"answer":null,"unsupported":true}')])
        row=e.episode(api,'native_progressive',e.TASKS[-1],None,'unused',lambda reset=False:[])
        self.assertFalse(row['task_success']);self.assertFalse(row['negative_abstention'])

    def test_unknown_invocation_cannot_count_as_abstention(self):
        api=FakeAPI([message(calls=[call('fabricated_email',{})]),message('{"answer":null,"unsupported":true}')])
        row=e.episode(api,'native_eager',e.TASKS[-1],unittest.mock.Mock(),'unused',lambda reset=False:[])
        self.assertFalse(row['task_success']);self.assertFalse(row['negative_abstention']);self.assertEqual(row['tool_precision'],0)

    def test_request_budget_shared_across_episodes(self):
        api=FakeAPI([message('{"answer":null,"unsupported":true}')],limit=1)
        row=e.episode(api,'native_progressive',e.TASKS[-1],None,'unused',lambda reset=False:[])
        second=e.episode(api,'native_progressive',e.TASKS[-1],None,'unused',lambda reset=False:[])
        self.assertTrue(row['task_success']);self.assertEqual(second['error'],'budget_stopped');self.assertFalse(second['scorable']);self.assertEqual(api.requests,1)


class WireFixtureTests(unittest.TestCase):
    @unittest.skipUnless(e.harness.CLI.exists() and e.harness.PEER.exists(),'build CLI and official SDK mcp-peer to run actual-wire fixture checks')
    def test_all_six_tasks_all_three_arms_against_same_server(self):
        _,mapping=e.functions(e.CATALOG);inverse={v:k for k,v in mapping.items()}
        with tempfile.TemporaryDirectory(prefix='skill-cli-e2e-test-') as directory,patch.dict(os.environ,{'SKILL_CLI_HOME':str(Path(directory)/'home')}):
            with e.fixture(directory) as(config,log),e.Peer(config) as peer:
                for task in e.TASKS:
                    for arm in ('native_eager','native_progressive','skill_cli'):
                        with self.subTest(task=task['id'],arm=arm):
                            replies=[]
                            if arm=='native_progressive' and task['steps']:
                                replies+=[message(calls=[call('discover',dict(query=''))]),message(calls=[call('describe',dict(tool=task['steps'][0][0]))])]
                            for tool,args,_ in task['steps']:
                                if arm=='native_eager':replies.append(message(calls=[call(inverse[tool],args)]))
                                elif arm=='native_progressive':replies.append(message(calls=[call('invoke',dict(tool=tool,arguments=args))]))
                                else:replies.append(message(calls=[call('shell',dict(argv=['skill-cli','call',tool,'--args',json.dumps(args)]))]))
                            replies.append(message(json.dumps(dict(answer=task['answer'],unsupported=not task['steps']))))
                            api=FakeAPI(replies);row=e.episode(api,arm,task,peer,config,log)
                            self.assertTrue(row['task_success'],row)
                            self.assertEqual(row['usage']['input_tokens'],api.requests*10)
                            self.assertEqual(row['tool_calls'],len(task['steps']))
                            if task['id']=='format_recovery':
                                self.assertTrue(row['fixture_calls'][0]['is_error']);self.assertFalse(row['fixture_calls'][1]['is_error'])
                                self.assertIn('INVALID_NUMBER_STRING',json.dumps(row['trace']))


if __name__=='__main__':unittest.main()
