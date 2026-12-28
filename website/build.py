"""将已登记的仓库 Markdown 转为相对路径的静态站，构建时校验页内和跨页链接。"""

import json
import posixpath
import re
import unicodedata
from html import escape
from pathlib import Path
from string import Template
from urllib.parse import quote, unquote, urlsplit

from markdown_it import MarkdownIt
from pygments import highlight
from pygments.formatters import HtmlFormatter
from pygments.lexers import get_lexer_by_name
from pygments.util import ClassNotFound

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
OUT = ROOT / ".tmp" / "site"
SITE = json.loads((HERE / "site.json").read_text("utf-8"))
REPO = "https://github.com/wcpe/" + SITE["name"]
PAGES = [entry for group in SITE["nav"].values() for entry in group]
ROUTES = {src: slug + ".html" for src, slug, _ in PAGES}
TEMPLATE = Template((HERE / "page.html").read_text("utf-8"))


def code_html(code, lang, attrs):
    try:
        lexer = get_lexer_by_name(lang or "text", stripnl=False, ensurenl=False)
    except ClassNotFound:
        return escape(code)
    return highlight(code, lexer, HtmlFormatter(nowrap=True))


# 禁用原始 HTML，避免示例中的标签在站点上变成可执行内容。
MD = MarkdownIt("commonmark", {"html": False, "highlight": code_html})
MD.enable(["table", "strikethrough"])


def anchor(text):
    # 保留 GitHub 中文标题链接中使用的汉字、连字符和下划线。
    return "".join(c for c in text.lower() if c in "-_ " or
                   unicodedata.category(c)[0] not in "PSCZ").replace(" ", "-")


def link(src, href, refs):
    url = urlsplit(href)
    if url.scheme or url.netloc:
        return href
    path = unquote(url.path)
    dest = posixpath.normpath(posixpath.join(posixpath.dirname(src), path)) if path else src
    target = (ROOT / dest).resolve()
    if not target.is_relative_to(ROOT) or not target.exists():
        raise ValueError(f"{src} 链接不存在或指向仓库外部：{href}")
    fragment = "#" + url.fragment if url.fragment else ""
    if dest in ROUTES:
        if fragment:
            refs.append((src, dest, unquote(url.fragment)))
        return (ROUTES[dest] if path else "") + fragment

    # 源码和维护者文件仅链接到 GitHub，不复制到 Pages 目录。
    view = "tree" if target.is_dir() else "blob"
    return f"{REPO}/{view}/main/{quote(dest)}{fragment}"


def read_page(src, title, refs, search):
    text = (ROOT / src).read_text("utf-8")
    if src == "README.md":
        # 站点页头已提供导航，不再显示指向本站的仓库导航和徽章。
        text = re.sub(r"(?m)^(?:\[中文文档\]\(https://wcpe\.github\.io/|\[!\[).*\n", "", text)
    tokens = MD.parse(text)
    ids, toc = set(), []
    for n, token in enumerate(tokens):
        if token.type == "heading_open":
            label = "".join(t.content for t in tokens[n + 1].children)
            base = anchor(label)
            slug, suffix = base, 0
            while slug in ids:
                suffix += 1
                slug = f"{base}-{suffix}"
            ids.add(slug)
            token.attrSet("id", slug)
            if token.tag == "h2":
                toc.append(f'<a href="#{escape(slug)}">{escape(label)}</a>')
            search.append([title, label, ROUTES[src] + "#" + slug, ""])
        elif token.type in ("inline", "fence"):
            if search:
                search[-1][3] += token.content + " "
            for child in token.children or []:
                if child.type == "link_open":
                    child.attrSet("href", link(src, child.attrGet("href"), refs))
                if child.type == "image":
                    child.attrSet("src", link(src, child.attrGet("src"), refs))
    if not tokens or tokens[0].tag != "h1" or sum(t.type == "heading_open" and t.tag == "h1"
                                                 for t in tokens) != 1:
        raise ValueError(f"{src} 需要一个置顶一级标题")
    content = MD.renderer.render(tokens, MD.options, {})
    if src == "README.md":
        # 开场介绍来自 README，首页仅额外提供两条快捷入口。
        intro, end, rest = content.partition("</p>")
        content = (
            f'<div class="intro"><strong>{escape(SITE["kind"])}</strong>{intro}{end}'
            f'<a class="start" href="#{escape(SITE["jump"])}">快速上手 ↓</a>'
            f'<a class="focus" href="{escape(SITE["focus"])}">{escape(SITE["action"])} →</a>'
            f'</div>{rest}'
        )
    return ids, "".join(toc), content


def navigation(src):
    sections = []
    for section, entries in SITE["nav"].items():
        links = []
        for path, _, title in entries:
            mark = ' aria-current="page"' if src == path else ""
            links.append(f'<a href="{ROUTES[path]}"{mark}>{escape(title)}</a>')
        sections.append(f'<h2>{escape(section)}</h2>{"".join(links)}')
    return "".join(sections)


def adjacent(idx, label):
    if not 0 <= idx < len(PAGES):
        return ""
    src, _, title = PAGES[idx]
    return f'<a href="{ROUTES[src]}"><small>{label}</small>{escape(title)}</a>'


def build():
    if len(set(ROUTES.values())) != len(PAGES) or ROUTES.get("README.md") != "index.html":
        raise ValueError("站点路径或来源重复，或未配置首页")
    # 新增指南必须在导航中登记，避免静默漏页。内部目录不会自动发布。
    missing = {p.relative_to(ROOT).as_posix() for p in (ROOT / "docs").glob("*.md")} - ROUTES.keys()
    if missing:
        raise ValueError(f"请在 website/site.json 登记文档：{sorted(missing)}")

    pages, anchors, refs, search = {}, {}, [], []
    for i, (src, slug, title) in enumerate(PAGES):
        anchors[src], toc, article = read_page(src, title, refs, search)
        pages[ROUTES[src]] = TEMPLATE.substitute(
            SITE, title=escape(title), repo=REPO, source=quote(src),
            nav=navigation(src), toc=toc, article=article, page=slug,
            previous=adjacent(i - 1, "上一页"), following=adjacent(i + 1, "下一页"),
        )
    refs.append(("首页", "README.md", SITE["jump"]))
    for src, dest, fragment in refs:
        if fragment not in anchors[dest]:
            raise ValueError(f"{src} 找不到 {dest}#{fragment}")
    if SITE["focus"] not in pages:
        raise ValueError("首页推荐链接未收录")

    pages["index.js"] = "const sections = " + json.dumps(search, ensure_ascii=False) + ";\n"
    for asset in ["docs.css", "docs.js", "logo.svg"]:
        pages[asset] = (HERE / asset).read_text("utf-8")
    OUT.mkdir(parents=True, exist_ok=True)
    # 上传目录只能包含本次明确生成的文件，防止本地旧页混入。
    if any(p.name not in pages or not p.is_file() or p.is_symlink() for p in OUT.iterdir()):
        raise ValueError("输出目录有无关内容，请检查后使用空的 .tmp/site 目录")
    for filename, content in pages.items():
        (OUT / filename).write_text(content, encoding="utf-8", newline="\n")
    print(f"{SITE['name']} 文档构建通过，{len(PAGES)} 页，{len(search)} 个可搜索章节")


if __name__ == "__main__":
    build()
