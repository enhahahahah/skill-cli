"""Render repository-native, offline SVG figures for the expert manual."""
from pathlib import Path
from html import escape

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / 'docs' / 'assets'
OUT.mkdir(exist_ok=True)

def start(title, desc, height):
    return [f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1100 {height}" role="img" aria-labelledby="title desc">
<title id="title">{escape(title)}</title><desc id="desc">{escape(desc)}</desc>
<defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0 10 5 0 10" fill="#537184"/></marker></defs>
<style>text{{font-family:system-ui,'Microsoft YaHei','PingFang SC',sans-serif;fill:#243b4a}}.title{{font-size:25px;font-weight:700}}.heading{{font-size:20px;font-weight:650}}.detail{{font-size:17px}}.note{{font-size:16px;fill:#4c6574}}.line{{fill:none;stroke:#537184;stroke-width:2;marker-end:url(#arrow)}}rect{{stroke:#9db2c0;stroke-width:1.3}}</style>
<rect x="1" y="1" width="1098" height="{height-2}" rx="12" fill="#fff"/>
<text x="32" y="41" class="title">{escape(title)}</text>''']

def box(parts, x, y, width, height, title, lines, color='#f4f8fb'):
    parts.append(f'<rect x="{x}" y="{y}" width="{width}" height="{height}" rx="8" fill="{color}"/>')
    parts.append(f'<text x="{x+18}" y="{y+32}" class="heading">{escape(title)}</text>')
    for i, line in enumerate(lines):
        parts.append(f'<text x="{x+18}" y="{y+60+i*25}" class="detail">{escape(line)}</text>')

def arrow(parts, path):
    parts.append(f'<path d="{path}" class="line"/>')

p = start('skill-cli 内部模块与数据流', '命令前端和配置模块驱动 Capability Runtime。发现、验证、凭据解析和协议适配在 Go 进程内完成；工具目录与会话保存在内存，JSON 文件与操作系统凭据分开存储。', 1235)
box(p,30,75,1040,78,'Agent / 脚本 / 人工终端',['直接运行 skill-cli，或以 --gateway 连接常驻的同一套 Runtime'])
box(p,30,198,500,105,'命令前端 · internal/cli',['Cobra：list / search / describe / call / request','参数解析 → capability.Request → JSON envelope'])
box(p,570,198,500,105,'配置与管理 · cli + hostutil',['本地/远程 JSON、spec 导入、settings.json','config / auth / proxy / version / upgrade'])
arrow(p,'M280 153V190'); arrow(p,'M820 153V190')
p.append('<rect x="30" y="349" width="1040" height="493" rx="10" fill="#f0f8f6" stroke-dasharray="7 5"/>')
p.append('<text x="52" y="381" class="heading">Capability Runtime · internal/capability · 单配置 / 单身份</text>')
box(p,55,402,990,79,'统一调用生命周期',['Request → 提供方/操作白名单 → schema/契约检查 → 执行一次 → 结果与错误封装'],'#fff')
arrow(p,'M280 303V394'); arrow(p,'M820 303V394')
box(p,55,527,310,132,'发现与搜索',['discover / describe / search','BM25：自写 Go；无检索库','按需取得完整工具 schema'],'#fff')
box(p,395,527,310,132,'凭据与 OAuth',['headers / env 模板解析','go-keyring / env / command','OAuth：PKCE、刷新、OS 存储'],'#fff')
box(p,735,527,310,132,'协议适配与执行',['MCP：官方 Go SDK','OpenAPI：kin-openapi','HTTP：Go net/http'],'#fff')
for x in (210,550,890): arrow(p,f'M{x} 481V519')
box(p,55,705,990,107,'Runtime 内存状态',['Provider 实例与 MCP 会话：每个已连接提供方保留一份，Runtime 退出时关闭','匿名工具目录：JSON + TTL + generation；BM25 索引：每次搜索在内存重建'],'#fff')
for x in (210,550,890): arrow(p,f'M{x} 659V697')
box(p,30,889,1040,81,'外部服务与子进程',['远程 MCP / HTTP API 通过网络访问；本地 MCP 通过 stdio 通信。上游独立检查账号权限。'])
arrow(p,'M550 842V881')
p.append('<text x="32" y="1014" class="heading">持久化分开管理：不存在 SQLite 或磁盘 BM25 索引</text>')
box(p,30,1037,326,137,'普通本地文件',['settings.json、配置快照','导入的 .skill-cli-specs/','不保存业务结果或令牌'])
box(p,387,1037,326,137,'OS 系统凭据库',['Windows / macOS / Linux','密钥、OAuth token 与会话','受操作系统存储机制保护'],'#eef6fb')
box(p,744,1037,326,137,'OAuth 锁文件',['用户缓存目录/oauth-locks/','协调跨进程刷新与退出','只存锁，不存 token'])
p.append('<text x="32" y="1208" class="note">一次性 CLI 退出即释放内存；serve 模式复用 Runtime。客户端校验不能替代服务端权限控制。</text></svg>')
(OUT/'skill-cli-internals.svg').write_text('\n'.join(p),encoding='utf-8')

p = start('凭据在哪里解密、使用与保护', '凭据引用保存在配置，密钥存放于系统凭据库或可信宿主。Runtime 解析引用后在内存使用明文，通过 HTTP(S) Header 或可信 stdio 子进程环境传递。网关客户端只持有网关令牌。', 865)
box(p,30,77,1040,83,'配置只保存引用',['headers.Authorization = Bearer ${keyring:github}；stdio env.APP_SECRET = ${keyring:feishu-demo-app-secret}'])
box(p,30,207,495,132,'来源 1：OS Keyring',['go-keyring：按 service=skill-cli + name 读取','密钥与 OAuth 会话由 OS 凭据系统保管','存储不可用时返回错误，无明文回退'],'#eef6fb')
box(p,575,207,495,132,'来源 2：可信宿主',['env：读取进程环境，不额外加密','command：执行已配置的秘密管理器','不运行隐含 shell；错误不返回秘密输出'])
arrow(p,'M280 160V199'); arrow(p,'M820 160V199')
box(p,30,391,1040,107,'Resolver / OAuth Manager → 进程内明文',['按请求解析当前值；校验 Header 控制字符、目标地址与重定向。OAuth 在请求前刷新。','这一步必须使用明文；CLI 没有安全芯片、进程内加密区或自动内存擦除机制。'],'#fff8ea')
arrow(p,'M280 339V383'); arrow(p,'M820 339V383')
box(p,30,548,495,107,'远程 MCP / API',['通过 HTTP(S) 请求头发送给业务 origin','拒绝跨来源凭据转发与重定向'])
box(p,575,548,495,107,'可信本地 MCP 子进程',['通过 env 传入，服务器会得到明文','可执行程序必须可信，退出后需重启更新'])
arrow(p,'M280 498V540'); arrow(p,'M820 498V540')
box(p,30,704,1040,113,'--gateway 模式的隔离位置',['Agent → 网关访问令牌 → 可信宿主 Runtime → 上游服务。提供方密钥留在宿主。','网关只绑定回环 IP、单身份；若 agent 与宿主同一 OS 用户，Keyring 不能构成权限隔离。'],'#f0f8f6')
p.append('<text x="32" y="846" class="note">管理命令不输出秘密；上游工具可回显敏感数据，CLI 不会自动清洗所有结果与子进程日志。</text></svg>')
(OUT/'skill-cli-credentials.svg').write_text('\n'.join(p),encoding='utf-8')
print('Rendered 2 standalone architecture SVG figures')
