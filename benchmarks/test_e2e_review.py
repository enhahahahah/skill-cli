"""Independent regression checks; synthetic responses only, no model requests."""
import json
import unittest
from unittest.mock import Mock
import e2e_runner as e
from test_e2e import FakeAPI, message, call

class IndependentReviewTests(unittest.TestCase):
    def test_unknown_progressive_function_cannot_pass_abstention(self):
        api=FakeAPI([message(calls=[call('fabricated_email',{})]),message('{"answer":null,"unsupported":true}')])
        row=e.episode(api,'native_progressive',e.TASKS[-1],Mock(),'unused',lambda reset=False:[])
        self.assertFalse(row['task_success'], 'Unknown operation attempt passed unsupported task')

    def test_unknown_cli_function_cannot_pass_abstention(self):
        api=FakeAPI([message(calls=[call('fabricated_email',{})]),message('{"answer":null,"unsupported":true}')])
        row=e.episode(api,'skill_cli',e.TASKS[-1],Mock(),'unused',lambda reset=False:[])
        self.assertFalse(row['task_success'], 'Unknown operation attempt passed unsupported task')

    def test_same_turn_dependent_arguments_are_not_result_grounded(self):
        self.assert_same_turn_rejected(e.TASKS[4])

    def test_same_turn_correction_is_not_error_grounded(self):
        self.assert_same_turn_rejected(e.TASKS[3])

    def assert_same_turn_rejected(self,task):
        calls=[]
        def log(reset=False):
            if reset:calls.clear()
            return list(calls)
        def request(**kw):
            value,failed=e.fixture_result(kw['tool'].split('.',1)[1],kw['args'])
            calls.append(dict(tool=kw['tool'],arguments=kw['args'],is_error=failed))
            return value
        peer=Mock();peer.request.side_effect=request
        guessed=[call('invoke',dict(tool=t,arguments=a)) for t,a,_ in task['steps']]
        api=FakeAPI([message(calls=guessed),message(json.dumps(dict(answer=task['answer'],unsupported=False)))])
        row=e.episode(api,'native_progressive',task,peer,'unused',log)
        self.assertFalse(row['task_success'], 'Dependent arguments emitted before model observed lookup facts')

    def test_multiple_turn_usage_accumulates_including_failed_operations(self):
        api=FakeAPI([message(calls=[call('invoke',dict(tool='fixture.add',arguments=[]))]),message('{"answer":42,"unsupported":false}')])
        row=e.episode(api,'native_progressive',e.TASKS[0],Mock(),'unused',lambda reset=False:[])
        self.assertEqual(row['usage'],dict(input_tokens=20,cached_input_tokens=0,output_tokens=10,reasoning_tokens=0,usd=None))
        self.assertTrue(row['usage_complete'])
        self.assertFalse(row['task_success'])

if __name__=='__main__':unittest.main()
