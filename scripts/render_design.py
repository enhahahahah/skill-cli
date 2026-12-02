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

p=begin('按需目录：先发现，再获取，再调用','Agent 通过 CLI 搜索网关上的少量摘要；CLI 仅获取选中 skill 的完整操作配置，网关持有供应商凭据并独立授权。',1190)
box(p,30,78,1060,80,'Agent / 脚本',['search → describe → call；通用 skill 不携带上千个插件的配置'])
p.append('<rect x="30" y="202" width="1060" height="306" rx="10" fill="#f2f7fb" stroke-dasharray="7 5"/>')
p.append('<text x="50" y="236" class="heading">skill-cli / 可选的本机 serve · 单身份执行上下文</text>')
box(p,52,264,320,124,'目录客户端【已实现】',['服务端搜索 top-k 摘要','按需 GET 一个 skill JSON','配置内包含操作 schema'],'white')
box(p,400,264,320,124,'Runtime【现有 + 扩展】',['配置校验、allow、参数验证','固定 revision / 契约检查','MCP / OpenAPI / HTTP 适配'],'white')
box(p,748,264,320,124,'缓存与凭据',['磁盘 skill JSON【已实现】','内存 BM25 / 会话【现有】','网关令牌：OS/可信宿主'],'white')
note(p,53,431,'只获取访问过的内容；不拉取完整目录；本地不需要 SQLite / 向量数据库。')
note(p,53,468,'再次使用时条件 GET：304 复用，200 更新；invoke 校验读取时的 revision。')
arrow(p,'M560 158V194')
box(p,30,551,1060,99,'统一 API：/api/v1/skills',['GET ?q=…  ·  GET /{id}  ·  POST /{id}/invoke','仅三个接口：搜索摘要、获取单个 skill 配置、调用插件中的操作'],'#eaf4fa')
arrow(p,'M560 508V543')
p.append('<rect x="30" y="694" width="1060" height="271" rx="10" fill="#f0f8f5" stroke-dasharray="7 5"/>')
p.append('<text x="50" y="729" class="heading">远端插件网关【设计】· 所有目录读取与业务调用均验证身份</text>')
box(p,52,758,320,129,'搜索与目录发布',['身份过滤 → 摘要检索','稳定 ID + 不可变 revision','搜索游标固定快照'],'white')
box(p,400,758,320,129,'配置与版本服务',['单 skill JSON + operations','ETag 条件读取 / revision','撤权、下架与版本变更'],'white')
box(p,748,758,320,129,'授权、路由与凭据',['tenant / principal / operation','供应商 token 留在网关','检查 revision 后解析执行计划'],'white')
note(p,53,931,'目录搜索的结果不是授权；缓存、版本号和只读注解都不能替代网关的实时检查。')
arrow(p,'M560 650V686')
box(p,30,1010,1060,99,'外部供应商 MCP / API',['腾讯文档、GitHub、飞书等；分别执行供应商侧权限与资源范围检查','目录发布存储与服务端检索引擎由网关选择，不成为客户端部署依赖'])
arrow(p,'M560 965V1002')
note(p,30,1156,'客户端模块已实现；远端网关需另行按三个接口契约部署。')
save(p,'gateway-lazy-architecture.svg')

def sequence(name,title,actors,steps,foot):
    height=195+len(steps)*88
    p=begin(title,'从上到下表示时间；箭头为请求与响应，虚线为返回。',height)
    xs=[140,420,700,980]
    for x,actor in zip(xs,actors):
        p.append(f'<rect x="{x-112}" y="74" width="224" height="52" rx="7" fill="#edf5fa"/>')
        p.append(f'<text x="{x}" y="106" text-anchor="middle" class="heading">{escape(actor)}</text>')
        p.append(f'<path d="M{x} 126V{height-75}" stroke="#bbcad4" stroke-dasharray="5 5"/>')
    for i,(src,dst,lines,returned) in enumerate(steps):
        y=177+i*88
        a,b=xs[src],xs[dst]
        for j,line in enumerate(lines):
            p.append(f'<text x="{(a+b)/2}" y="{y-16-(len(lines)-1-j)*22}" text-anchor="middle" class="detail">{escape(line)}</text>')
        dash=' stroke-dasharray="6 4"' if returned else ''
        p.append(f'<path d="M{a} {y}H{b}" class="line"{dash}/>')
    note(p,30,height-24,foot)
    save(p,name)

sequence('gateway-search-sequence.svg','交互一：搜索摘要 → 选择一个 skill',
 ['Agent','skill-cli','插件网关','目录 / 检索索引'],[
 (0,1,['搜索：读取在线文档'],False),
 (1,2,['GET /api/v1/skills','?q=在线文档&limit=5'],False),
 (2,3,['按身份过滤，再检索排序'],False),
 (3,2,['5 个摘要 + 固定快照游标'],True),
 (2,1,['摘要，无完整配置和 schema'],True),
 (1,0,['展示少量候选'],True),
 (0,1,['选中 tencent-docs'],False),
 (1,2,['GET /api/v1/skills/{id}'],False),
 (2,1,['skill JSON：operations','+ revision + ETag'],True),
 ],'选择之前不下载单 skill 配置；读取配置之后也不连接其他插件。')

sequence('gateway-invoke-sequence.svg','交互二：describe 读配置，call 走统一 invoke',
 ['Agent','skill-cli / Runtime','插件网关','供应商 MCP / API'],[
 (0,1,['describe github.get_me'],False),
 (1,2,['GET /api/v1/skills/github','可带 If-None-Match'],False),
 (2,1,['304 / skill JSON + operations'],True),
 (1,0,['本地提取 get_me 的 schema'],True),
 (0,1,['call github.get_me','CLI 在本地验证参数'],False),
 (1,2,['POST /api/v1/skills/github/invoke','get_me + revision=3 + arguments'],False),
 (2,3,['授权并检查 revision=3','再转成 MCP / HTTP 调用'],False),
 (3,2,['业务结果 / 明确错误'],True),
 (2,1,['统一结果信封'],True),
 (1,0,['结构化结果；不自动重放失败'],True),
 ],'CLI 不直连供应商，也不调用独立工具/schema 接口；供应商令牌仅由网关使用。')

sequence('gateway-revision-sequence.svg','交互五：读取后发生升级，拒绝旧版本调用',
 ['Agent','skill-cli / Runtime','插件网关','当前配置 / 版本'],[
 (0,1,['call 使用已读取的 revision=3'],False),
 (1,2,['POST /api/v1/skills/github/invoke','operation + revision=3 + arguments'],False),
 (2,3,['授权后读取当前执行配置'],False),
 (3,2,['当前 revision=4'],True),
 (2,1,['409 REVISION_CHANGED','未发起供应商业务调用'],True),
 (1,2,['GET /api/v1/skills/github'],False),
 (2,1,['新版配置 + revision=4'],True),
 (1,0,['返回变化信息，重新检查参数','不自动重放原业务操作'],True),
 ],'revision 仅放在 JSON 请求体中；不提供历史版本 URL，也不偷偷按新版执行旧请求。')

sequence('gateway-delta-sequence.svg','交互三：使用时检查版本，不批量同步',
 ['Agent','skill-cli','插件网关','本地缓存'],[
 (0,1,['再次使用已缓存的 skill'],False),
 (1,3,['读取当前配置和 ETag'],False),
 (3,1,['已缓存 revision=7'],True),
 (1,2,['GET /api/v1/skills/{id}','If-None-Match: 原 ETag'],False),
 (2,1,['未变化：304；变化：200 + 新配置'],True),
 (1,3,['200 完整校验后原子写入','304 则复用完整缓存'],False),
 (1,0,['使用当前确认的版本继续'],True),
 ],'只检查正在使用的 skill；第一阶段没有批量 check、全局 delta 或历史版本接口。')

sequence('gateway-auth-sequence.svg','交互四：撤权后，缓存和 ETag 不能放行',
 ['Agent / 账号','skill-cli','插件网关','身份 / 权限服务'],[
 (0,1,['选择一个已有缓存的 skill'],False),
 (1,2,['带网关身份的条件 GET','提交同分区 ETag'],False),
 (2,3,['先检查当前身份与可见范围'],False),
 (3,2,['已撤权 / 当前不可见'],True),
 (2,1,['404 SKILL_NOT_AVAILABLE','不返回 304，不泄露目录'],True),
 (1,0,['停止；不回退旧版本调用'],True),
 ],'切换账号先切换缓存分区；invoke 也独立授权，不能把目录检查当成永久许可。')

p=begin('单 skill 缓存状态机','配置文件不可变保存，latest 指针与可用性可变化；失败不发布半份新配置。',785)
box(p,30,95,300,106,'absent · 未获取',['首次选择某个 skill','没有本地配置'])
box(p,410,95,300,106,'fetching · 获取中',['只下载选中的 skill','校验身份 / revision / 内容'])
box(p,790,95,300,106,'ready · 可用缓存',['配置完整，版本固定','使用前仍确认可见性'])
arrow(p,'M330 147H402'); note(p,338,132,'选择')
arrow(p,'M710 147H782'); note(p,715,132,'200')
box(p,30,361,300,131,'失败 · 不发布',['超时 / 内容无效 / 中断','保留旧不可变文件','本次请求明确失败'],'#fff8ed')
box(p,790,361,300,131,'stale · 待更新',['invoke 返回版本变化','重新 GET 并校验配置','不自动重放原业务调用'],'#fff8ed')
arrow(p,'M560 201V287H180V353'); note(p,260,276,'失败')
arrow(p,'M940 201V353'); note(p,954,284,'版本变化')
arrow(p,'M790 420H755V252H560V209'); note(p,585,242,'重新获取并验证')
box(p,410,609,680,107,'unavailable · 停止使用',['404 / 当前不可见：不回退其他账号或旧版本','每次 invoke 均由网关实时检查权限和 revision'],'#fcefed')
arrow(p,'M1090 160H1105V664H1098');
note(p,455,571,'撤权 / 下架 / 不可见')
arrow(p,'M940 492V601')
note(p,30,755,'同身份条件 GET 返回 304 时保持 ready；账号或 visibility 改变后使用另一缓存分区。')
save(p,'gateway-cache-state.svg')

# OpenAPI sources and business endpoints have separate lifecycles.
p=begin('OpenAPI 导入与业务地址解析','来源验证后选择快照或引用；业务地址覆盖独立保存。',700)
box(p,30,80,510,110,'定义来源 · --spec',['本地文件 / HTTP(S) URL','下载凭据只绑定来源 origin'])
box(p,580,80,510,110,'业务地址 · --url / --clear-url',['传入：更新覆盖；省略：保留旧值','清除覆盖后跟随 servers'])
arrow(p,'M285 190V230H420V250')
arrow(p,'M835 190V230H700V250')
box(p,180,250,760,100,'暂存候选配置 · 全部校验后发布',['--replace 仅确认替换定义；不调用业务 API','失败保留旧配置与旧地址'], '#edf7f4')
arrow(p,'M420 350V380H285V400')
arrow(p,'M700 350V380H835V400')
box(p,30,400,510,105,'默认快照',['.skill-cli-specs/<SHA-256>.json','spec_base_url 保留远程相对地址基准'])
box(p,580,400,510,105,'--reference 引用',['原始 URL / 绝对本地文件','下一次加载时读取当前定义'])
arrow(p,'M285 505V540H420V565')
arrow(p,'M835 505V540H700V565')
box(p,30,565,1060,100,'Runtime · 解析业务 origin → 认证 → 执行一次',['优先 url 覆盖，否则选择可用 servers；业务凭据不用于下载','实际目标进入 plan 契约；servers 改变目标时拒绝旧契约'], '#edf4fc')
save(p,'openapi-import-flow.svg')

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
html='''<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="description" content="skill-cli 技术设计：按需插件目录、三个 /api/v1/skills 接口、条件版本检查、内部模块与凭据边界。"><title>skill-cli 技术设计 · 架构与交互图</title><style>'''+css+'''</style></head><body><header><div class="bar"><a class="brand" href="#design">skill-cli</a><span>技术设计 / 架构与交互图</span><a href="expert-guide.html">使用手册</a></div></header><div class="page"><p class="intro">技术设计文档 · 现有实现与拟新增协议分开说明 · 2026-12-01</p><div class="tools"><input id="filter" type="search" aria-label="搜索设计章节" placeholder="搜索：API、版本、缓存、撤权、BM25…"><button id="print" type="button">打印 / 保存 PDF</button></div><details open><summary>文档目录</summary><nav>'''+toc+'''</nav></details><p id="empty" hidden>没有找到匹配章节。</p><main id="design">'''+body+'''</main><footer>接口前缀：/api/v1/skills · <a href="technical-design.zh-CN.md">Markdown 原文</a> · 图示已内嵌，无外部字体、图片或脚本依赖，可离线阅读。</footer></div><dialog id="zoom-dialog" aria-label="放大图示"><button class="close" type="button">关闭 · Esc</button><img alt=""></dialog><div id="notice" role="status" aria-live="polite"></div><script>'''+js+'''</script></body></html>'''
html=html.replace('<details open><summary>文档目录', f'<details open><summary>图示索引（{body.count("<figure ")} 张）</summary><nav>'+figure_index+'</nav></details><details><summary>文档目录',1)
(ROOT/'docs/architecture.html').write_text(html,encoding='utf-8')
print(f'Rendered architecture.html: {len(headings)} chapters, {html.count("<svg ")} inline figures')
