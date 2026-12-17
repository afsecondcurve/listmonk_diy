# Admin language Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 后台默认简体中文，可按浏览器切换英文。

**Architecture:** 启动时预计算两个只读语言包。按请求 Cookie 选择同一个包用于标题、模板和前端字典，不修改全局语言。

**Tech Stack:** Go、Echo、html/template、原生 select。

---

### Task 1: 语言选择与渲染
- [ ] 在 `cmd/admin_language_test.go` 用 `httptest.NewRequest("GET", "/admin", nil)` 验证缺省、非法、en、zh-CN 交替访问及中文缺失回退。运行 `go test ./cmd -run TestAdminLanguage`，先确认缺少实现。
- [ ] `cmd/main.go` 初始化 `cmd/admin.go` 中的语言缓存；`cmd/public.go` 以 `locale := app.adminLanguage(c)` 选择 `Lang`、`ConfigJS.Lang`、`L`、`I18nJS`；各后台 View 的标题使用 `a.adminLanguage(c).L.T`。再次运行测试应通过。

### Task 2: 切换入口与验收
- [ ] 测试渲染 `static/admin/views/base.html`，先确认没有语言选择器。添加 `lang` 与原生选择器，选择后写入 `lm_admin_lang`，`Max-Age=31536000; SameSite=Lax`，仅限后台路径，重新访问当前 URL。
- [ ] 运行 `go test ./cmd ./internal/i18n`、`git diff --check`，预期通过；审阅差异后 `git commit -m '功能：后台支持按浏览器切换简体中文和英文'`。
