"""Generate offline design diagrams and the standalone technical-design HTML."""
from pathlib import Path
from html import escape
import re
import markdown

ROOT = Path(__file__).resolve().parent.parent
ASSETS = ROOT / 'docs/assets'
ASSETS.mkdir(exist_ok=True)

def begin(title, desc, height):
    return [f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1120 {height}" role="img" aria-labelledby="title desc">
<title id="title">{escape(title)}</title><desc id="desc">{escape(desc)}</desc>
<defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0 10 5 0 10" fill="#527589"/></marker></defs>
<style>text{{font-family:system-ui,'Microsoft YaHei','PingFang SC',sans-serif;fill:#203c4e}}.title{{font-size:25px;font-weight:700}}.heading{{font-size:20px;font-weight:650}}.detail{{font-size:17px}}.note{{font-size:16px;fill:#506d7e}}.line{{fill:none;stroke:#527589;stroke-width:2;marker-end:url(#arrow)}}rect{{stroke:#9bb3c3;stroke-width:1.3}}</style>
<rect x="1" y="1" width="1118" height="{height-2}" rx="12" fill="white"/>
<text x="30" y="42" class="title">{escape(title)}</text>''']

def box(p,x,y,w,h,title,lines,color='#f4f8fb'):
    p.append(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="8" fill="{color}"/>')
    p.append(f'<text x="{x+17}" y="{y+31}" class="heading">{escape(title)}</text>')
    for i,line in enumerate(lines):
        p.append(f'<text x="{x+17}" y="{y+60+i*25}" class="detail">{escape(line)}</text>')

def arrow(p,path): p.append(f'<path d="{path}" class="line"/>')
def note(p,x,y,text): p.append(f'<text x="{x}" y="{y}" class="note">{escape(text)}</text>')
def save(p,name):
    p.append('</svg>')
    (ASSETS/name).write_text('\n'.join(p),encoding='utf-8')

# Native installation, discovery, and execution are the default architecture.
p=begin('skill-cli 原生架构与内部模块','Runtime 协调本机定义、渐进发现、凭据和协议执行；远端目录和网关为显式可选模式。',1080)
box(p,30,80,1060,85,'Agent / 脚本 / 终端',['import SOURCE → list / search → describe → call'])
arrow(p,'M560 165V205')
box(p,30,205,1060,90,'命令与导入 · internal/cli',['Cobra · 自动格式识别 · schema 参数 / raw HTTP curl 风格参数'])
arrow(p,'M560 295V340')
box(p,30,340,1060,100,'Capability Runtime · 协调调用生命周期',['选择明确来源 → 白名单 / 输入 / 契约检查 → 解析凭据 → 执行一次 → JSON'], '#edf7f4')
arrow(p,'M200 440V490');arrow(p,'M560 440V490');arrow(p,'M920 440V490')
box(p,30,490,330,125,'发现与检索',['本机 Capability / 有界候选','自写 Go BM25 · 中文片段','无检索库 / SQLite / 向量服务'])
box(p,395,490,330,125,'凭据与 OAuth',['go-keyring / env / 可信命令','OS 凭据库 · PKCE / 设备授权','请求前刷新，不重放 401'])
box(p,760,490,330,125,'协议适配与执行',['MCP 官方 Go SDK','OpenAPI kin-openapi','HTTP net/http · 单次传输'])
arrow(p,'M200 615V665');arrow(p,'M560 615V665');arrow(p,'M920 615V665')
box(p,30,665,1060,105,'Runtime 内存状态',['提供方实例 / MCP 活动会话；进程退出关闭','索引按需在内存构建；持久化记录不持有连接'], '#edf7f4')
box(p,30,815,330,165,'本机注册表 / 规范快照',['profiles/<ID>/providers/','记录含定义、来源和 Capability','同 profile 的 specs/<hash>.json','公共元数据；私有来源实时发现'])
box(p,395,815,330,165,'系统凭据与协调锁',['Windows / macOS / Linux','token 与 OAuth 会话在 OS 库','oauth-locks 只保存锁','同 OS 用户不是隔离边界'])
box(p,760,815,330,165,'显式文件与结果',['JSON 结果库：明文、TTL/配额','下载：私有暂存、SHA-256','原子发布、不默认覆盖','不把路径交给网关打开'])
note(p,30,1035,'可选：serve 复用 Runtime；远端执行目录只在显式 --catalog 下工作，不是原生回源。')
save(p,'native-runtime-architecture.svg')

p=begin('导入服务：校验后安装','来源、业务目标和凭据绑定分别验证；失败保留现有定义。',735)
box(p,30,85,1060,90,'明确来源 · import SOURCE',['MCP 入口 / OpenAPI、Swagger JSON-YAML；--name / --type 可明确指定'])
arrow(p,'M560 175V220')
box(p,30,220,1060,115,'检测与候选验证',['下载来源认证独立于业务认证；禁重定向、跨来源秘密转发','解析 schema / 白名单 / 目标；只探测元数据，不调用业务'], '#edf7f4')
arrow(p,'M350 335V390');arrow(p,'M790 335V390')
box(p,30,390,510,140,'默认安装当前 profile',['providers/<name>.json：定义 / 来源 / Capability','specs/<hash>.json：规范快照','重名需 --replace；失败保留旧记录'])
box(p,580,390,510,140,'--out FILE 导出',['仅输出隔离配置，不改注册表','--config FILE 运行该隔离定义','不合并、不静默安装、不自动回源'])
arrow(p,'M285 530V575H560V610')
box(p,30,610,1060,80,'本机渐进发现',['公开可缓存目录离线读取；敏感来源实时探测；更新规范需明确重导入'])
save(p,'native-install-flow.svg')

p=begin('渐进发现：先摘要，再一个 schema','索引读取元数据与向模型输出完整内容分开。',690)
box(p,30,85,1060,85,'本机注册表',['Provider 定义 + 可持久化 Capability；私有来源实时发现'])
arrow(p,'M560 170V210')
box(p,30,210,1060,90,'search：少量候选',['BM25 / 标识符拆分 / 有界中文片段 / 显式术语别名'])
arrow(p,'M560 300V340')
box(p,30,340,1060,85,'describe provider 或 provider.operation',['查看服务，或只输出一个操作的完整 schema'])
arrow(p,'M560 425V465')
box(p,30,465,1060,90,'call：明确目标，校验后执行',['名称建议不会自动执行；拼错操作不降级为 HTTP'], '#edf7f4')
note(p,30,620,'没有匹配 ≠ 服务失败；本地说明 ≠ 在线 / 授权 / 业务成功；refresh 失败不能伪装成功。')
save(p,'native-discovery-flow.svg')

p=begin('统一 call：检查与执行一次','schema 操作与 raw HTTP 共用边界，仍保留各自语义。',790)
box(p,30,80,510,110,'provider.operation',['Schema 参数 / --args 文件','--dry-run 返回契约摘要'])
box(p,580,80,510,110,'provider /path 或完整 URL',['raw curl 风格参数；无操作 schema','完整 URL 临时定义，无凭据继承'])
arrow(p,'M285 190V240H560V275');arrow(p,'M835 190V240H560V275')
box(p,30,275,1060,115,'Runtime：精确来源与执行前验证',['白名单 / 目的地址 / Header / 大小 / 输入 / expected contract','raw dry-run 不发 HTTP / 不发布文件；未知 schema ID 不降级'], '#edf7f4')
arrow(p,'M560 390V440')
box(p,30,440,1060,95,'适配器执行一次',['MCP tools/call 或 HTTP；凭据按固定目标解析；拒绝重定向'])
arrow(p,'M560 535V580')
box(p,30,580,1060,100,'结果与错误',['一条 JSON 信封 / 非零失败；检查服务商业务 code','字段选择 / 保存回执不改变原错误；下载私有原子发布'])
note(p,30,745,'超时、断连、取消、输出失败可能已有上游效果：保留任务 / 调用 ID，不能自动重放 mutation。')
save(p,'native-call-flow.svg')

# Local and remote configuration share the native loader and execution path.
p=begin('一个 Config：本机文件或完整 URL','当前两条 GET：配置与完整规范；原生加载不安装、不转换策略。',825)
box(p,30,80,1060,95,'--config FILE 或 /api/v1/skill-configs/weekly-report',['同一对象：可选 name / 正整数 revision / description + providers'])
arrow(p,'M560 175V215')
box(p,30,215,1060,110,'describe：安全配置 / Provider 摘要',['仅安全元数据和存在性提示；不取秘密，不打印 Header / env / command 值','Provider.operation describe 才获取完整操作 schema；摘要不是原配置快照'])
arrow(p,'M560 325V365')
box(p,30,365,1060,115,'原生 Runtime：完整配置直接执行',['allow / headers / OAuth / pagination 保留；远端信任规则仍执行','OpenAPI：GET /{name}/providers/{provider}/openapi 完整 JSON/YAML'])
arrow(p,'M560 480V520')
box(p,30,520,1060,110,'native call · 不写注册表、不丢失策略',['下载来源鉴权与业务鉴权独立，不跨来源自动转发','显式 --out 导出完整规范化配置到私有文件，不等于安全摘要'], '#edf7f4')
box(p,30,670,1060,105,'每命令完整配置 GET；当前 CLI 不做 ETag 缓存',['服务端仍先重新授权再304；已知规范 URL 可一次 GET 导入','未来 Skill / 配置列表尚未实现；旧 --catalog /skills 需独立迁移'])
save(p,'skill-config-directory-flow.svg')

# Render the final design as one offline document, with all diagrams inline.
source=(ROOT/'docs/technical-design.zh-CN.md').read_text(encoding='utf-8')
body=markdown.markdown(source,extensions=['fenced_code','tables','toc'])
def inline(match):
    name=match.group(1)
    svg=(ASSETS/name).read_text(encoding='utf-8')
    prefix=Path(name).stem
    svg=re.sub(r'\bid="([^"]+)"',lambda m:f'id="{prefix}-{m.group(1)}"',svg)
    svg=re.sub(r'url\(#([^\)]+)\)',lambda m:f'url(#{prefix}-{m.group(1)})',svg)
    svg=svg.replace('aria-labelledby="title desc"',f'aria-labelledby="{prefix}-title {prefix}-desc"')
    return f'<figure class="diagram" id="figure-{prefix}">'+svg+'<button class="zoom" type="button">放大图示</button></figure>'
body=re.sub(r'<p><img[^>]+src="assets/([a-z-]+\.svg)"[^>]*/?></p>',inline,body)
headings=re.findall(r'<h2 id="([^"]+)">(.*?)</h2>',body)
toc=''.join(f'<a href="#{i}">{t}</a>' for i,t in headings)
figure_index=''.join(f'<a href="#{i}">{t}</a>' for i,t in re.findall(r'<figure[^>]*id="([^"]+)"[^>]*>\s*<svg[^>]*>\s*<title[^>]*>(.*?)</title>',body,re.S))
body=re.sub(r'(<h2 id="[^"]+">)',r'</section><section>\1',body)
body='<section>'+body+'</section>'
css='''
:root{--ink:#233e50;--muted:#5b7180;--line:#dce5eb;--blue:#165ea8}*{box-sizing:border-box}html{scroll-behavior:smooth;scroll-padding-top:24px}body{margin:0;color:var(--ink);background:#fff;font:16px/1.85 system-ui,"Microsoft YaHei",sans-serif}a{color:var(--blue);text-underline-offset:3px}header{border-bottom:1px solid var(--line);background:#f5f8fb}.bar{max-width:1160px;margin:auto;padding:17px 30px;display:flex;gap:24px;align-items:center}.brand{font:700 21px Consolas,monospace;text-decoration:none;color:var(--ink)}.bar span{color:var(--muted);font-size:14px}.bar a:last-child{margin-left:auto;font-size:14px}.page{max-width:1160px;margin:auto;padding:28px 30px 70px}main{max-width:1040px}h1{font-size:34px;line-height:1.5;font-weight:650;margin:10px 0 20px}h2{font-size:26px;line-height:1.6;margin:0 0 18px;font-weight:650}h3{font-size:20px;margin:26px 0 12px}p{margin:12px 0 19px}section{padding:30px 0;border-bottom:1px solid var(--line)}section:first-child{padding-top:0}.intro{font-size:13px;color:var(--muted)}.tools{display:flex;gap:12px;margin:18px 0}.tools input{flex:1;min-width:0;padding:8px 12px;border:1px solid #aebec9;border-radius:5px;font:inherit}button{font:14px system-ui;cursor:pointer;background:white;border:1px solid #b6c7d4;border-radius:5px;padding:8px 12px;color:var(--ink)}details{border:1px solid var(--line);border-radius:6px;background:#f8fafc;padding:16px 20px;margin:22px 0}summary{cursor:pointer;font-weight:650}nav{display:grid;grid-template-columns:1fr 1fr;gap:6px 22px;margin-top:13px}nav a{font-size:14px;text-decoration:none}pre{position:relative;overflow:auto;padding:42px 18px 18px;margin:20px 0 26px;border:1px solid var(--line);border-radius:6px;background:#f5f7fa;font:14px/1.7 Consolas,monospace}code{background:#eff3f6;padding:2px 4px;font:0.9em Consolas,monospace;border-radius:3px}pre code{font:inherit;background:none;padding:0}.copy{position:absolute;right:9px;top:7px;font-size:12px;padding:3px 10px}.table-wrap{overflow:auto}table{border-collapse:collapse;width:100%;font-size:14px;margin:18px 0 25px}th,td{border:1px solid var(--line);text-align:left;vertical-align:top;padding:10px 12px}th{background:#f4f7fa}.diagram{margin:24px 0;border:1px solid var(--line);border-radius:8px;padding:12px;overflow:auto;background:white}.diagram svg{display:block;width:100%;height:auto;min-width:680px}.zoom{display:block;margin:10px 0 0 auto;font-size:12px}li{margin:7px 0}dialog{width:min(1500px,96vw);max-height:94vh;padding:18px;border:1px solid var(--line);border-radius:9px}dialog::backdrop{background:#1a304bb8}dialog img{display:block;width:100%;height:auto}dialog .close{position:sticky;top:0;display:block;margin-left:auto;background:white;z-index:1}#empty{padding:15px;background:#fff5db}footer{color:var(--muted);font-size:13px;padding-top:25px}button:focus-visible,a:focus-visible,input:focus-visible{outline:3px solid #81b4ef;outline-offset:3px}#notice{position:fixed;right:20px;bottom:20px;background:#243d50;color:#fff;border-radius:5px;padding:8px 15px}#notice:empty{display:none}@media(max-width:650px){.page,.bar{padding-left:17px;padding-right:17px}.bar{flex-wrap:wrap;gap:12px}nav{grid-template-columns:1fr}h1{font-size:28px}h2{font-size:23px}.tools{flex-wrap:wrap}.tools input{flex-basis:100%}pre{font-size:12px}.diagram{padding:6px}}@media(prefers-reduced-motion:reduce){html{scroll-behavior:auto}}@media print{header,.tools,details,.copy,.zoom,dialog,#notice{display:none}.page{padding:0}section[hidden]{display:block!important}.diagram svg{min-width:0}.diagram{break-inside:avoid;border:0;padding:0}h2,h3{break-after:avoid}pre{white-space:pre-wrap;padding:12px}a{color:inherit}section{padding:20px 0}}
'''
js='''
const modal=document.getElementById('zoom-dialog'),img=modal.querySelector('img');document.querySelectorAll('.zoom').forEach(b=>b.addEventListener('click',()=>{const svg=b.parentElement.querySelector('svg');img.src='data:image/svg+xml;charset=utf-8,'+encodeURIComponent(svg.outerHTML);img.alt=svg.querySelector('title')?.textContent||'架构与交互图';modal.showModal()}));modal.querySelector('.close').addEventListener('click',()=>modal.close());modal.addEventListener('close',()=>img.removeAttribute('src'));
document.querySelectorAll('table').forEach(t=>{const d=document.createElement('div');d.className='table-wrap';t.before(d);d.append(t)});let timer;document.querySelectorAll('pre').forEach(p=>{const b=document.createElement('button');b.className='copy';b.textContent='复制';b.addEventListener('click',async()=>{const c=p.querySelector('code');try{await navigator.clipboard.writeText(c.textContent);document.getElementById('notice').textContent='已复制';clearTimeout(timer);timer=setTimeout(()=>document.getElementById('notice').textContent='',1600)}catch{const r=document.createRange();r.selectNodeContents(c);const s=getSelection();s.removeAllRanges();s.addRange(r)}});p.append(b)});
document.getElementById('filter').addEventListener('input',e=>{const q=e.target.value.trim().toLowerCase();let n=0;document.querySelectorAll('main>section').forEach((s,i)=>{const show=i===0||!q||s.textContent.toLowerCase().includes(q);s.hidden=!show;if(show&&i>0)n++});document.getElementById('empty').hidden=n>0||!q});document.getElementById('print').addEventListener('click',()=>window.print());
'''
html='''<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="description" content="skill-cli 技术设计：本机注册表、渐进发现、统一调用、凭据与可选网关边界。"><title>skill-cli 技术设计 · 架构与交互图</title><style>'''+css+'''</style></head><body><header><div class="bar"><a class="brand" href="#design">skill-cli</a><span>技术设计 / 架构与交互图</span><a href="expert-guide.html">使用手册</a></div></header><div class="page"><p class="intro">技术设计文档 · 原生 CLI、本机安装与可选网关</p><div class="tools"><input id="filter" type="search" aria-label="搜索设计章节" placeholder="搜索：API、版本、缓存、撤权、BM25…"><button id="print" type="button">打印 / 保存 PDF</button></div><details open><summary>文档目录</summary><nav>'''+toc+'''</nav></details><p id="empty" hidden>没有找到匹配章节。</p><main id="design">'''+body+'''</main><footer>原生 CLI 与可选目录 · <a href="technical-design.zh-CN.md">Markdown 原文</a> · 图示已内嵌，无外部字体、图片或脚本依赖，可离线阅读。</footer></div><dialog id="zoom-dialog" aria-label="放大图示"><button class="close" type="button">关闭 · Esc</button><img alt=""></dialog><div id="notice" role="status" aria-live="polite"></div><script>'''+js+'''</script></body></html>'''
html=html.replace('<details open><summary>文档目录', f'<details open><summary>图示索引（{body.count("<figure ")} 张）</summary><nav>'+figure_index+'</nav></details><details><summary>文档目录',1)
(ROOT/'docs/architecture.html').write_text(html,encoding='utf-8')
print(f'Rendered architecture.html: {len(headings)} chapters, {html.count("<svg ")} inline figures')

# A focused, printable API reference shares the same offline stylesheet.
api_source=ROOT/'docs/skill-config-directory.zh-CN.md'
if api_source.exists():
    api_body=markdown.markdown(api_source.read_text(encoding='utf-8'),extensions=['fenced_code','tables','toc'])
    api_body=re.sub(r'<p><img[^>]+src="assets/([a-z-]+\.svg)"[^>]*/?></p>',inline,api_body)
    api_html='<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>skill-cli Skill 与配置 API 清单</title><style>'+css+'</style></head><body><header><div class="bar"><a class="brand" href="expert-guide.html">skill-cli</a><span>Skill 配置目录 API</span><a href="architecture.html">技术设计</a></div></header><div class="page"><main>'+api_body+'</main><footer><a href="skill-config-directory.zh-CN.md">Markdown 原文</a> · 离线可读 / 可打印</footer></div></body></html>'
    (ROOT/'docs/skill-config-directory.html').write_text(api_html,encoding='utf-8')
    print('Rendered skill-config-directory.html')
