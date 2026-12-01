"""Export the module design as editable SVG and a shareable PNG."""
from pathlib import Path
from html import escape
import math
from PIL import Image, ImageDraw, ImageFont

ROOT=Path(__file__).resolve().parent.parent
OUT=ROOT/'docs/assets'
OUT.mkdir(exist_ok=True)
W,H=1120,1250
image=Image.new('RGB',(W,H),'white')
draw=ImageDraw.Draw(image)
font_path=Path('C:/Windows/Fonts/msyh.ttc')
if not font_path.exists():
    raise SystemExit('PNG export requires a CJK font; configure font_path for this platform.')
fonts={size:ImageFont.truetype(str(font_path),size) for size in [17,18,20,26]}
svg=[f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" role="img" aria-labelledby="title desc">
<title id="title">skill-cli 模块设计</title><desc id="desc">命令前端通过 Runtime 协调配置、发现、凭据、协议执行；新增 Catalog Client 和按身份版本隔离的元数据磁盘缓存。现有模块实线，拟新增模块虚线。</desc>
<style>text{{font-family:system-ui,'Microsoft YaHei','PingFang SC',sans-serif;fill:#213e50}}</style>''']

def text(x,y,value,size=18,color='#213e50',bold=False):
    draw.text((x,y),value,font=fonts[size],fill=color)
    svg.append(f'<text x="{x}" y="{y+size}" font-size="{size}" fill="{color}"'+(' font-weight="650"' if bold else '')+'>'+escape(value)+'</text>')

def rect(x,y,w,h,fill='#f3f7fa',stroke='#9fb6c5',dashed=False):
    draw.rounded_rectangle((x,y,x+w,y+h),radius=8,fill=fill,outline=None if dashed else stroke,width=2)
    if dashed:
        for a in range(x+8,x+w-8,15):
            draw.line((a,y,min(a+8,x+w-8),y),fill=stroke,width=2)
            draw.line((a,y+h,min(a+8,x+w-8),y+h),fill=stroke,width=2)
        for b in range(y+8,y+h-8,15):
            draw.line((x,b,x,min(b+8,y+h-8)),fill=stroke,width=2)
            draw.line((x+w,b,x+w,min(b+8,y+h-8)),fill=stroke,width=2)
    svg.append(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="8" fill="{fill}" stroke="{stroke}" stroke-width="2"'+(' stroke-dasharray="8 7"' if dashed else '')+'/>')

def box(x,y,w,h,title,lines,new=False):
    rect(x,y,w,h,'#fff8e9' if new else '#fff','#c19c52' if new else '#9fb6c5',new)
    text(x+16,y+15,title,20,bold=True)
    for i,line in enumerate(lines):
        assert draw.textlength(line,font=fonts[17])<=w-32,(title,line)
        text(x+16,y+52+27*i,line,17)

def arrow(x,y,end_y):
    draw.line((x,y,x,end_y-8),fill='#4e748b',width=3)
    draw.polygon([(x,end_y),(x-7,end_y-12),(x+7,end_y-12)],fill='#4e748b')
    svg.append(f'<path d="M{x} {y}V{end_y-8}" stroke="#4e748b" stroke-width="3"/><path d="M{x-7} {end_y-12}L{x} {end_y}L{x+7} {end_y-12}" fill="#4e748b"/>')

text(30,20,'skill-cli 模块设计',26,bold=True)
text(30,60,'实线：现有模块 / 扩展现有模块    虚线：拟新增模块',17,color='#526e7e')
rect(30,105,1060,88,'#edf5fb')
text(48,117,'CLI 命令前端 · internal/cli · Cobra',20,bold=True)
text(48,152,'search / list / describe / call / request；解析参数，输出统一 JSON 信封',18)
arrow(560,193,239)
rect(30,248,1060,104,'#eaf4f1')
text(48,261,'Runtime 调度层 · internal/capability',20,bold=True)
text(48,297,'Request 分发 → 操作白名单 → 按需装载 → 参数与契约检查 → 执行与错误处理',18)
arrow(560,352,394)
rect(30,403,1060,532,'#f7fafc')
text(48,416,'职责模块：由 Runtime 协调，不是六个独立部署的服务',18,bold=True)
box(50,466,326,187,'配置管理【现有】',[
 '本地 / 远程 JSON 校验',
 'MCP / OpenAPI 导入',
 '代理、版本与升级设置',
 '目录连接设置：待扩展'])
box(397,466,326,187,'发现与搜索【扩展】',[
 '本地 BM25：自写 Go',
 '远端跨插件搜索：待接入',
 '只向 agent 返回少量摘要',
 'describe 展示目标操作 schema'])
box(744,466,326,187,'凭据与 OAuth【现有】',[
 'headers / env 模板解析',
 'go-keyring / env / command',
 'PKCE、回调、令牌刷新',
 '秘密不写入目录配置'])
box(50,699,326,187,'Catalog Client【新增】',[
 'GET /api/v1/skills?q=…',
 '按需获取单个 skill JSON',
 '配置包含该 skill 的操作',
 'ETag 条件请求与版本校验'],new=True)
box(397,699,326,187,'元数据缓存【扩展】',[
 '现有：匿名目录内存 TTL',
 '新增：按身份 / 版本存 JSON',
 'ETag / invoke revision 校验',
 '不缓存业务调用结果'])
box(744,699,326,187,'协议执行【扩展】',[
 '直连：MCP / OpenAPI / HTTP',
 '网关：POST /{id}/invoke',
 '请求体附 operation / revision',
 '供应商协议转换留在网关'])
arrow(560,935,980)
rect(30,989,1060,111,'#edf5fb')
text(48,1003,'外部执行边界',20,bold=True)
text(48,1037,'插件网关：/api/v1/skills…，持有供应商凭据并实时授权',18)
text(48,1066,'本地配置模式：也可直接连接 MCP / OpenAPI / HTTP 服务',18)
text(30,1142,'存储：系统凭据库保存秘密；Runtime 保存内存状态；目录磁盘缓存属于新增设计。',17)
text(30,1177,'检索：无第三方 BM25 库，无 SQLite，无本地向量数据库。',17)
text(30,1212,'客户端校验不替代服务端授权；同 OS 用户进程不能只靠 Keyring 相互隔离。',17)
svg.append('</svg>')
(OUT/'skill-cli-module-design.svg').write_text('\n'.join(svg),encoding='utf-8')
image.save(OUT/'skill-cli-module-design.png')
print('Rendered skill-cli-module-design.svg and .png')
