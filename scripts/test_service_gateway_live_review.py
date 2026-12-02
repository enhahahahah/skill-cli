import importlib.util
import json
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('service_gateway_live',Path(__file__).with_name('service_gateway_live.py'))
live = importlib.util.module_from_spec(spec)
spec.loader.exec_module(live)

class LiveChecksReview(unittest.TestCase):
    def test_domain_error_rejected_even_when_mcp_error_flag_is_false(self):
        for tool, error in [('dingtalk.getDepartmentDetail',{'errcode':40014,'errmsg':'sensitive-upstream-message','result':{}}),('feishu_app.tenant_v2_tenant_query',{'code':99991663,'msg':'sensitive-upstream-message','tenant':{'name':'private-tenant'}})]:
            value = {'isError':False,'content':[{'type':'text','text':json.dumps(error)}]}
            self.assertFalse(live.check(tool,value))
    def test_positive_read_contracts(self):
        for tool, data in [('dingtalk.getDepartmentDetail',{'errcode':0,'result':{'dept_id':1}}),('feishu_app.tenant_v2_tenant_query',{'code':0,'tenant':{'name':'fixture'}}),('github.get_me',{'login':'fixture'})]:
            self.assertTrue(live.check(tool,{'isError':False,'content':[{'type':'text','text':json.dumps(data)}]}))
    def test_malformed_results_are_failed_contracts(self):
        for value in [None,[],{'content':None},{'content':[None]},{'content':[{'type':'text','text':{}}]}]:
            with self.subTest(value_type=type(value).__name__):
                self.assertFalse(live.check('github.get_me',value))
    def test_explicit_mcp_failure_is_never_success(self):
        self.assertFalse(live.check('github.get_me',{'isError':True,'content':[{'type':'text','text':'{"login":"fixture"}'}]}))

    def test_report_never_contains_records_tokens_or_untrusted_error_codes(self):
        secret = 'sensitive-record-and-token-marker'
        for wire in [{'ok':True,'data':{'content':[{'type':'text','text':json.dumps({'login':secret})}]}}, {'ok':False,'code':secret,'error':secret,'hint':secret,'data':secret}]:
            row = live.observation('github.get_me',wire,1.234)
            self.assertNotIn(secret,json.dumps(row))
            self.assertEqual(set(row),{'tool','transport_ok','contract_check','cli_code','elapsed_ms'})
        self.assertFalse(live.observation('github.get_me',None,0)['contract_check'])
    def test_distinct_ports_and_finite_allocation(self):
        with patch.object(live,'port',side_effect=[7331,7331,7332]):
            self.assertEqual(live.gateway_ports(),(7331,7332))
        with patch.object(live,'port',return_value=7331) as allocate:
            with self.assertRaises(RuntimeError):live.gateway_ports()
            self.assertEqual(allocate.call_count,17)

if __name__=='__main__':unittest.main()
