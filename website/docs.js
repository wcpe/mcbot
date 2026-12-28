"use strict";

const menu = document.querySelector("#menu");
const sidebar = document.querySelector("#sidebar");
const dialog = document.querySelector("dialog");
const input = dialog.querySelector("input");
const results = document.querySelector("#results");

function toggleMenu(open) {
  sidebar.classList.toggle("open", open);
  menu.setAttribute("aria-expanded", String(open));
}

menu.addEventListener("click", () => toggleMenu(!sidebar.classList.contains("open")));
document.addEventListener("click", event => {
  if (!sidebar.contains(event.target) && !menu.contains(event.target)) toggleMenu(false);
});

// 按章节搜索，优先显示标题匹配。每个关键词都要命中，不依赖外部分词服务。
function search() {
  const query = input.value.trim().toLowerCase();
  const words = query.split(/\s+/);
  const matches = [];
  for (const [page, heading, url, text] of sections) {
    const title = (page + " " + heading).toLowerCase();
    const body = text.toLowerCase();
    if (!words.every(word => title.includes(word) || body.includes(word))) continue;
    const pos = Math.max(0, body.indexOf(words[0]) - 24);
    matches.push({page, heading, url, snippet: text.slice(pos, pos + 110),
      priority: title.includes(query) ? 1 : 0});
  }
  matches.sort((a, b) => b.priority - a.priority);
  results.replaceChildren();
  for (const item of matches) {
    const link = document.createElement("a");
    const summary = document.createElement("small");
    link.href = item.url;
    link.textContent = item.page + " · " + item.heading;
    summary.textContent = item.snippet;
    link.append(summary);
    results.append(link);
  }
  dialog.querySelector("p").textContent = matches.length
    ? "找到 " + matches.length + " 个章节" : "未找到匹配内容，请尝试其他关键词";
}

function openSearch() {
  input.value = "";
  search();
  dialog.showModal();
  input.focus();
}

document.querySelector("#search").addEventListener("click", openSearch);
input.addEventListener("input", search);
results.addEventListener("click", () => dialog.close());
document.addEventListener("keydown", event => {
  if (event.key === "Escape") toggleMenu(false);
  if (event.key === "/" && !dialog.open && !event.ctrlKey && !event.altKey && !event.metaKey) {
    event.preventDefault();
    openSearch();
  }
  if (dialog.open && event.target === input && event.key === "Enter") {
    event.preventDefault();
    results.querySelector("a")?.click();
  }
});

for (const code of document.querySelectorAll("pre > code")) {
  const toolbar = document.createElement("div");
  toolbar.className = "toolbar";
  toolbar.textContent = code.className.replace("language-", "") || "text";
  const copy = document.createElement("button");
  copy.textContent = "复制";
  copy.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(code.textContent);
      copy.textContent = "已复制";
    } catch {
      copy.textContent = "请手动复制";
    }
    setTimeout(() => { copy.textContent = "复制"; }, 1800);
  });
  toolbar.append(copy);
  code.parentElement.before(toolbar);
}

const headings = [...document.querySelectorAll("article h2")];
const anchors = [...document.querySelectorAll("aside a")];
let current = -1;
function markHeading() {
  const position = headings.findLastIndex(heading => heading.getBoundingClientRect().top <= 120);
  if (position === current) return;
  anchors[current]?.removeAttribute("aria-current");
  anchors[position]?.setAttribute("aria-current", "location");
  current = position;
}
markHeading();
document.addEventListener("scroll", markHeading, {passive: true});
