import unittest
from unittest.mock import patch

from model_runner import API, BudgetExceeded, cli_dispatch, parse_selection


class ModelOptionsTest(unittest.TestCase):
    def test_reasoning_effort_request_cap_and_no_redirect(self):
        class Response:
            status_code = 200
            def json(self):
                return {'choices': [{'message': {'content': '{"selected_tools":[]}'}}], 'usage': {'prompt_tokens': 12, 'completion_tokens': 8}}
        api = API('https://example.invalid/v1', 'synthetic-key', 'GLM-5.3', 512, reasoning_effort='medium', max_requests=1)
        with patch('model_runner.requests.post', return_value=Response()) as post:
            api.complete([], [], 'native_eager')
            self.assertEqual(post.call_args.kwargs['json']['reasoning_effort'], 'medium')
            self.assertFalse(post.call_args.kwargs['allow_redirects'])
            self.assertEqual(post.call_args.kwargs['json']['tool_choice'], 'auto')
            with self.assertRaises(BudgetExceeded):
                api.complete([], [], 'native_eager')
            self.assertEqual(post.call_count, 1)

    def test_answer_extraction_does_not_guess_or_choose_conflicting_answers(self):
        self.assertEqual(parse_selection('Answer:\n```json\n{"selected_tools":["p.t"]}\n```'), ['p.t'])
        for text in ['I choose p.t', '{"selected_tools":[]} {"selected_tools":["p.t"]}', '{"selected_tools":"p.t"}']:
            with self.assertRaises(ValueError):parse_selection(text)

    def test_selection_sandbox_blocks_identity_and_output_overrides(self):
        for flag in ['--catalog=http://127.0.0.1/api/v1/skills', '--catalog-credential=private', '--profile=private', '--output-file=leak.json', '--store-result', '--proxy=http://other.example']:
            with self.assertRaises(ValueError):
                cli_dispatch('unused', {'argv': ['skill-cli', 'capabilities', 'call', flag]})

    def test_invalid_provider_usage_cannot_support_a_cost_claim(self):
        for usage in [
            {'prompt_tokens': -1, 'completion_tokens': 2},
            {'prompt_tokens': True, 'completion_tokens': 2},
            {'prompt_tokens': 1.5, 'completion_tokens': 2},
            {'prompt_tokens': 1, 'completion_tokens': 2, 'prompt_tokens_details': {'cached_tokens': 2}},
            {'prompt_tokens': 1, 'completion_tokens': 2, 'completion_tokens_details': {'reasoning_tokens': 3}},
        ]:
            class Response:
                status_code=200
                def json(self):return {'usage':usage}
            api=API('https://example.invalid/v1','fake','test',20)
            with patch('model_runner.requests.post',return_value=Response()):
                with self.assertRaises(RuntimeError):api.complete([],[],'native_eager')
            self.assertEqual(api.unknown_usage_requests,1)


if __name__ == '__main__':
    unittest.main()
