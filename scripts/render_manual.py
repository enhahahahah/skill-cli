"""Render the single Markdown source into a standalone Chinese HTML manual.
Requires the optional Python 'markdown' package; never runs CLI commands.
"""
from pathlib import Path
import re
import markdown

ROOT=Path(__file__).resolve().parent.parent
source=ROOT/'docs/usage.zh-CN.md'
text=source.read_text(encoding='utf8')
body=markdown.markdown(text,extensions=['fenced_code','tables','toc'])
def repository_link(match):
    href=match.group(1)
    if ':' in href or href.startswith(('#','/')):
        return match.group(0)
    path,separator,fragment=href.partition('#')
    if Path(path).suffix.lower() not in {'.md','.json','.yaml','.yml'}:
        return match.group(0)
    try:
        relative=(source.parent/path).resolve().relative_to(ROOT).as_posix()
    except ValueError:
        return match.group(0)
    return 'href="https://github.com/wolvever/skill-cli/blob/main/'+relative+(separator+fragment if separator else '')+'"'

body=re.sub(r'href="([^"]+)"',repository_link,body)
# Keep diagrams inline so the HTML remains one offline, printable document.
# Prefix SVG identifiers to avoid marker/title collisions between figures.
def inline_diagram(match):
    name=match.group(1)
    svg=(ROOT/'docs/assets'/name).read_text(encoding='utf8')
    prefix=Path(name).stem
    svg=re.sub(r'\bid="([^"]+)"',lambda m:f'id="{prefix}-{m.group(1)}"',svg)
    svg=re.sub(r'url\(#([^\)]+)\)',lambda m:f'url(#{prefix}-{m.group(1)})',svg)
    svg=svg.replace('aria-labelledby="title desc"',f'aria-labelledby="{prefix}-title {prefix}-desc"')
    return '<figure class="architecture implementation">'+svg+'</figure>'
body=re.sub(r'<p><img[^>]+src="assets/(skill-cli-[a-z-]+\.svg)"[^>]*/?></p>',inline_diagram,body)
headings=re.findall(r'<h2 id="([^"]+)">(.*?)</h2>',body)
nav=''.join(f'<a href="#{ident}">{title}</a>' for ident,title in headings)
body=re.sub(r'<h2 id="([^"]+)">',r'</section><section id="section-\1"><h2 id="\1">',body)
body='<section>'+body+'</section>'
toc='<details class="toc" open><summary>本页目录</summary><nav aria-label="本页目录">'+nav+'</nav></details>'
body=body.replace('</section>',toc+'</section>',1)
# Adjacent short literals: Python 3.9 misreads a multi-byte character that crosses its 1024-byte source buffer.
diagram=('''<figure class="architecture"><svg viewBox="0 0 1000 390" role="img" aria-labelledby="arch-title arch-desc"><title id="arch-title">插件配置分发与业务调用架构</title><desc id="arch-desc">离线流水线生成配置，发布到 BOS。客户端同步配置并通过插件网关访问 API 或 MCP。插件 hub 同时管理网关。网关独立执行身份和权限检查。</desc><defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0 10 5 0 10" fill="#617787"/></marker></defs><g fill="#f4f7fa" stroke="#a4b5c3"><rect x="20" y="35" width="150" height="65" rx="5"/><rect x="245" y="35" width="145" height="65" rx="5"/><rect x="245" y="155" width="145" height="65" rx="5"/>'''
'''<rect x="245" y="275" width="145" height="65" rx="5"/><rect x="480" y="275" width="145" height="65" rx="5"/><rect x="710" y="150" width="140" height="75" rx="5"/><rect x="900" y="115" width="85" height="60" rx="5"/><rect x="900" y="210" width="85" height="60" rx="5"/></g><g fill="#183348" text-anchor="middle" font-size="18"><text x="95" y="64">离线流水线</text><text x="95" y="87" font-size="13">生成与发布目录</text><text x="317" y="73">Plugin Hub</text><text x="317" y="185">conf → BOS</text><text x="317" y="206" font-size="13">版本化配置</text><text x="317" y="304">本地 / 远程配置</text><text x="317" y="327" font-size="13">下载、验证与同步</text><text x="553" y="314">'''
'''skill-cli</text><text x="780" y="180">插件网关</text><text x="780" y="205" font-size="13">身份与权限检查</text><text x="942" y="150" font-size="16">API 服务</text><text x="942" y="245" font-size="16">MCP 服务</text></g><g stroke="#617787" stroke-width="2" fill="none" marker-end="url(#arrow)"><path d="M171 67H238"/><path d="M95 101V187H238"/><path d="M317 221V268"/><path d="M391 307H473"/><path d="M626 307H780V232"/><path d="M391 67H780V143"/><path d="M851 179H875V145H893"/><path d="M875 180V240H893"/></g><text x="475" y="365" fill="#637786" font-size="14">客户端可被修改；网关不能依赖客户端声明的“已验证 / 已审批”。</text></svg><figcaption>建议部署结构。短期凭据由可信宿主与插件网关协作管理。</figcaption>'''
'''</figure>''')
body=re.sub(r'(<h2[^>]*>12\. 插件发布架构与安全边界</h2>)',r'\1'+diagram,body)
css='''
:root{--ink:#253746;--muted:#596d7c;--line:#dce3e8;--blue:#1967d2;--paper:#fff}*{box-sizing:border-box}html{scroll-padding-top:30px;scroll-behavior:smooth}body{margin:0;background:var(--paper);color:var(--ink);font:16px/1.9 system-ui,"Microsoft YaHei","PingFang SC",sans-serif}a{color:var(--blue);text-underline-offset:3px}header{border-bottom:1px solid var(--line);background:#f7f9fb}.bar{max-width:1080px;margin:auto;padding:17px 28px;display:flex;gap:25px;align-items:center}.brand{font:700 22px Consolas,monospace;text-decoration:none;color:#183348}.bar span{color:var(--muted);font-size:14px}.bar a:last-child{margin-left:auto;font-size:14px}.tabs{border-bottom:1px solid var(--line)}.tabs div{max-width:1080px;margin:auto;display:flex;gap:30px;padding:12px 28px;font-size:14px}.tabs a{text-decoration:none}.tabs a:first-child{font-weight:700;color:#253746}.page{max-width:1080px;margin:auto;padding:26px 28px 60px}.breadcrumb{font-size:13px;color:var(--muted);margin:0 0 14px}.tools{display:flex;gap:15px;align-items:center;margin:15px 0}.badge{font-size:12px;padding:3px 9px;border:1px solid #cbd6e0;background:#eff5fb;border-radius:4px}input{font:inherit;flex:1;min-width:0;border:1px solid #a8b8c6;border-radius:5px;padding:7px 12px}main{max-width:920px}h1{font-size:36px;line-height:1.5;letter-spacing:0;margin:25px 0 12px;font-weight:600}h2{font-size:26px;font-weight:600;line-height:1.6;margin:0 0 20px}h3{font-size:20px;font-weight:600;line-height:1.6;margin:28px 0 12px}p{margin:12px 0 18px}section{padding:30px 0;border-bottom:1px solid var(--line)}section:first-child{padding-top:0}.toc{border:1px solid var(--line);background:#fafbfd;padding:18px 24px;margin:24px 0;max-width:920px}.toc summary{font-weight:600;cursor:pointer}.toc nav{display:grid;grid-template-columns:1fr 1fr;gap:5px 22px;margin-top:13px}.toc a{font-size:14px;text-decoration:none}pre{position:relative;padding:40px 18px 18px;background:#f5f7f9;border:1px solid #e0e6eb;border-radius:5px;overflow:auto;line-height:1.65;font:14px/1.7 Consolas,"Liberation Mono",monospace;margin:20px 0 25px}code{font-family:Consolas,"Liberation Mono",monospace;font-size:.9em;background:#f0f3f5;padding:2px 4px;border-radius:3px}pre code{background:none;padding:0;font:inherit}.copy{position:absolute;right:10px;top:7px;color:#3e596b;background:white;border:1px solid #cad5de;border-radius:4px;padding:3px 10px;font-size:12px;cursor:pointer}.language-label{position:absolute;top:9px;left:18px;font:12px system-ui;color:var(--muted)}table{border-collapse:collapse;width:100%;font-size:14px;margin:20px 0}th,td{border:1px solid var(--line);padding:10px 12px;text-align:left;vertical-align:top}th{background:#f5f7fa;font-weight:600}.table-scroll{overflow:auto}blockquote{border-left:4px solid #83a9d6;padding:10px 18px;background:#f2f7fd;margin:20px 0}ul,ol{padding-left:25px}li{margin:7px 0}.architecture{margin:25px 0;padding:18px;border:1px solid var(--line);overflow:auto;border-radius:5px}.architecture svg{display:block;width:100%;height:auto;min-width:680px}.architecture text{font-family:system-ui,"Microsoft YaHei",sans-serif}.architecture figcaption{font-size:13px;color:var(--muted);margin-top:10px}footer{font-size:13px;color:var(--muted);padding-top:30px}button:focus-visible,a:focus-visible,input:focus-visible{outline:3px solid #79a9e8;outline-offset:3px}#status{position:fixed;right:20px;bottom:20px;background:#253746;color:white;padding:10px 18px;border-radius:5px;font-size:14px}#status:empty{display:none}.skip{position:absolute;left:-9999px}.skip:focus{left:20px;top:20px;background:#fff;z-index:5;padding:8px}#empty{background:#fff5dc;padding:14px}body[hidden]{display:none}@media(max-width:650px){.bar,.page{padding-left:18px;padding-right:18px}.bar{gap:12px;flex-wrap:wrap}.bar span{font-size:12px}.tabs div{padding-left:18px;gap:20px}.toc nav{grid-template-columns:1fr}h1{font-size:30px}h2{font-size:23px}pre{font-size:12px}.tools{flex-wrap:wrap}.tools input{flex-basis:100%}section{padding:24px 0}}@media(prefers-reduced-motion:reduce){html{scroll-behavior:auto}}@media print{header,.tabs,.tools,.toc,.copy,.language-label{display:none}pre{white-space:pre-wrap;overflow:visible;padding:15px}section[hidden]{display:block!important}.architecture svg{min-width:0}.page{padding:0}a{color:inherit}h2{break-after:avoid}pre,table,.architecture{break-inside:avoid}}
'''
js='''
let timer;function tell(t){document.getElementById('status').textContent=t;clearTimeout(timer);timer=setTimeout(()=>document.getElementById('status').textContent='',2000)}
document.querySelectorAll('pre').forEach(pre=>{const code=pre.querySelector('code');if(!code)return;const label=document.createElement('span');label.className='language-label';label.textContent=code.className.includes('powershell')?'PowerShell':code.className.includes('json')?'JSON':'Bash / 通用命令（见正文）';const b=document.createElement('button');b.className='copy';b.textContent='复制';b.type='button';b.addEventListener('click',async()=>{try{await navigator.clipboard.writeText(code.textContent);tell('已复制')}catch{const r=document.createRange();r.selectNodeContents(code);const s=getSelection();s.removeAllRanges();s.addRange(r);tell('文本已选中，请按 Ctrl+C / Cmd+C')}});pre.append(label,b)});
document.querySelectorAll('table').forEach(t=>{const wrap=document.createElement('div');wrap.className='table-scroll';t.before(wrap);wrap.append(t)});
document.getElementById('filter').addEventListener('input',e=>{const q=e.target.value.trim().toLowerCase();let count=0;document.querySelectorAll('main>section').forEach((s,i)=>{const show=i===0||!q||s.textContent.toLowerCase().includes(q);s.hidden=!show;if(show&&i>0)count++});document.getElementById('empty').hidden=count>0||!q});
'''
html='''<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="description" content="skill-cli 中文说明手册：安装、配置分发、MCP/OpenAPI 导入、简化调用、OAuth、代理与版本升级。"><title>skill-cli 使用手册 · 配置、调用与升级</title><style>'''+css+'''</style></head><body><a class="skip" href="#manual">跳到正文</a><header><div class="bar"><a class="brand" href="#manual">skill-cli</a><span>开发者文档 / 中文说明手册</span><a href="https://github.com/wolvever/skill-cli">GitHub</a></div></header><div class="tabs"><div><a href="#manual">使用指南</a><a href="usage.zh-CN.md">Markdown 原文</a><a href="https://github.com/wolvever/skill-cli/blob/main/README.md">项目说明</a></div></div><div class="page"><p class="breadcrumb">文档 / skill-cli / 安装、配置与调用</p><div class="tools"><span class="badge">ALPHA</span><span class="badge">Bash + PowerShell</span><input id="filter" type="search" aria-label="搜索本页章节" placeholder="搜索本页：config、代理、OAuth、升级…"></div><p id="empty" hidden>未找到匹配章节，请尝试其他关键词。</p><main id="manual">'''+body+'''</main><footer>skill-cli 中文使用手册 · 示例域名与程序路径按实际部署替换。页面无外部字体、图片或脚本，可离线阅读。</footer></div><div id="status" role="status" aria-live="polite"></div><script>'''+js+'''</script></body></html>'''
(ROOT/'docs/expert-guide.html').write_text(html,encoding='utf8')
print('Rendered standard manual:',len(html.encode('utf8')),'bytes;',len(headings),'chapters')
