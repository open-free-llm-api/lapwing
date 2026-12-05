## Human Note / 本人说明

<!-- Required. In your own words, briefly explain what you want to change and why. Do not paste AI-generated text here. -->
<!-- 必填。请用你自己的话简述改动目的和思路，请勿直接粘贴 AI 生成的套话。 -->



## Summary / 改动概述

<!-- Describe what this PR changes and how it works. / 简要说明本 PR 修改了什么以及实现方式。 -->

-

## Related Issue / 关联 Issue

<!-- Use "Fixes #123" to auto-close the issue on merge. / 使用 "Fixes #123" 可在合并时自动关闭对应 Issue。 -->

Fixes #

## Screenshots / 截图对比

<!-- Required for UI changes; delete this section if not applicable. / 涉及界面修改时请附上前后截图，不涉及可删除本节。 -->

| Before / 修改前 | After / 修改后 |
|-----------------|----------------|
|                 |                |

## Checklist / 提交前检查

- [ ] `cd web && npm run check:i18n && npm run build` passes / 前端构建与双语 i18n 校验通过
- [ ] `go test -race ./internal/...` passes / Go 后端单测与竞态检测通过
- [ ] Updated both `web/src/i18n/locales/en.json` and `zh.json` (and `cmd/desktop/locales.json` if tray strings changed) / 涉及文案变更已同步更新中英文翻译
- [ ] No real API keys, project IDs, personal home paths, `.db` files, or third-party relay/affiliate links included / 确认不包含真实密钥、个人路径、数据库文件或中转/返佣链接
- [ ] I have read, understood, and personally tested every change in this PR / 我已通读、理解并亲自实测本次提交的所有改动
