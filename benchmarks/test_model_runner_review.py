import unittest
from unittest.mock import patch
from model_runner import API,episode,parse_selection

class ModelRunnerReview(unittest.TestCase):
    def test_malformed_usage_shapes_stop_unknown_cost_comparisons(self):
        for value in [[], {'usage':[]}, {'usage':{'prompt_tokens':1,'completion_tokens':2,'prompt_tokens_details':'not-an-object'}},{'usage':{'prompt_tokens':1,'completion_tokens':2,'completion_tokens_details':[]}}]:
            with self.subTest(shape=type(value).__name__):
                class Response:
                    status_code=200
                    def json(self):return value
                api=API('https://example.invalid/v1','synthetic-key','fake-model',20)
                with patch('model_runner.requests.post',return_value=Response()):
                    with self.assertRaises(RuntimeError):api.complete([],[],'native_eager')
                self.assertEqual(api.unknown_usage_requests,1)
    def test_pacing_uses_request_start_floor_and_reports_only_explicit_pause(self):
        class Response:
            status_code=200
            def json(self):return {'usage':{'prompt_tokens':10,'completion_tokens':2},'choices':[]}
        api=API('https://example.invalid/v1','synthetic','fake',20,request_spacing=2)
        with patch('model_runner.requests.post',return_value=Response()) as post,patch('model_runner.time.perf_counter',side_effect=[100,100,100.5,100.5,102,102]),patch('model_runner.time.sleep') as sleep:
            api.complete([],[],'native_eager');api.complete([],[],'skill_cli')
            sleep.assert_called_once_with(1.5)
            self.assertEqual(post.call_count,2)
            self.assertEqual(api.pause_seconds,1.5)
    def test_known_usage_but_invalid_answer_is_not_success(self):
        class FakeAPI:
            rates=None;unknown_usage_requests=0;pause_seconds=0
            def complete(self,*_):
                return {'choices':[{'message':{'role':'assistant','content':'I choose p.t'}}]},dict(input_tokens=7,cached_input_tokens=0,output_tokens=3,reasoning_tokens=0,usd=None)
        row=episode(FakeAPI(),'native_eager',{'id':'x','group':'positive','prompt':'find it','gold_tools':['p.t']},[{'id':'p.t','inputSchema':{'type':'object'}}],None,None)
        self.assertFalse(row['valid_output']);self.assertFalse(row['exact_match']);self.assertTrue(row['usage_complete']);self.assertEqual(row['usage']['input_tokens'],7)
    def test_native_function_selection_never_invokes_external_tools(self):
        class FakeAPI:
            rates=None;unknown_usage_requests=0;pause_seconds=0
            def complete(self,*_):
                return {'choices':[{'message':{'role':'assistant','tool_calls':[{'id':'c','type':'function','function':{'name':'cap_0','arguments':'{}'}}]}}]},dict(input_tokens=7,cached_input_tokens=0,output_tokens=3,reasoning_tokens=0,usd=None)
        with patch('model_runner.dispatch',side_effect=AssertionError('external capability invoked')):
            row=episode(FakeAPI(),'native_eager',{'id':'x','group':'positive','prompt':'find it','gold_tools':['p.t']},[{'id':'p.t','inputSchema':{'type':'object'}}],None,None)
        self.assertTrue(row['exact_match']);self.assertTrue(row['valid_output'])
    def test_prose_answer_extracts_one_unambiguous_json_without_inferred_ids(self):
        self.assertEqual(parse_selection('Reasoning mentions x.y. Final: ```json\n{"selected_tools":["p.t"]}\n```'),['p.t'])
        with self.assertRaises(ValueError):parse_selection('Final {"selected_tools":[]} alternative {"selected_tools":["p.t"]}')

if __name__=='__main__':unittest.main()
