# Git 提交规范

- 格式 `<type>(<scope>): <中文描述>`，结尾不加句号；type 英文小写（feat/fix/refactor/docs/chore/test/build/ci/perf）
- 正文中文，空行分隔，写「为什么改」与「改动要点」，不复述 diff
- 禁止 AI 署名/工具水印/Co-authored-by；作者 wxys233 <1837019522@qq.com>
- 一次提交只做一件事
- 禁止 --amend 已 push 提交、禁止 --no-verify 跳 hooks
- 除纯文档/版本 bump 外一律走 PR；squash 合并标题手写带 `(#n)`，正文纯文本无 Markdown 标记
