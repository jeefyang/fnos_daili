# AGENTS.md

## Agent skills

### Issue tracker

GitHub Issues in `jeefyang/fnos_daili`, managed with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Default five-role vocabulary, each label string equal to its role: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

single-context: one root `GLOSSARY.md` and `docs/adr/`. See `docs/agents/domain.md`.

## Releases

每次改动托管台都要提升版本号并写清更新内容：

- 版本唯一定义在 `internal/version/version.go`，Makefile 的 `MANAGER_VERSION` 同步更新。
- 在 `CHANGELOG.md` 顶部加一条：版本、日期、`>` 摘要、改动列表。
- 打包时 `build-manager` 会自动读取 `CHANGELOG.md`，把每个版本的摘要按最新在前汇总进 fpk manifest 的 `desc`；不需要再手写 `MANAGER_NOTES`。
