# 版本与发版

- 语义化版本 vX.Y.Z；协议库/go module 用 git tag 发版
- 破坏性变更（公开 API 签名/行为语义）必须升 minor 以上并在 CHANGELOG 显著标注迁移说明
- CHANGELOG 累积追加：Unreleased 段平时累积，发版提升为版本段
- 版本号只在打 tag 时确定，开发期不预告
