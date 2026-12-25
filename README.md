# GitPulse

一个轻量的终端 Git 实时监控与 AI 摘要工具（Go + Bubble Tea + SQLite）。

- **实时监听新提交与拉取**：无侵入监听 `.git/logs/HEAD`，每次 `git commit`、`git pull`、`git merge`、`git rebase` 自动触发异步 AI 总结（不冲突 `husky` 等项目 Hooks）。
- **最近 20 条时间线视图**：在终端分栏展示最近 20 条 commit 的时间、作者与 AI 一句话总结，支持一键切换正序/倒序与查看改动要点。
- **本地持久化与导出**：自动以 `commit_hash` 为主键缓存到 SQLite（不重复消耗 Token），并支持自动同步或一键导出到本地 Markdown / JSON 文件。

---

## 安装

需要 Go 1.24+（编译时会自动拉取依赖）：

```bash
git clone https://github.com/sung1011/gitpulse.git
cd gitpulse
make install
```

安装完成后，把 `$(go env GOPATH)/bin` 加入 `PATH`，即可在任意 Git 仓库中直接运行：

```bash
git pulse
```

或者直接编译当前目录运行：

```bash
go build -o git-pulse ./cmd/gitpulse
./git-pulse
```

---

## 配置 AI 模型（默认支持 Gemini）

`gitpulse` 默认使用 **Gemini** 的 OpenAI 兼容接口（`gemini-2.5-flash`），只需设置一个环境变量即可开箱即用：

### 1. 使用 Gemini（推荐 / 默认）

```bash
export GEMINI_API_KEY="your-gemini-api-key"
git pulse
```

### 2. 使用其他 OpenAI 兼容模型（OpenAI / DeepSeek / OpenRouter / 本地 Ollama）

```bash
# OpenAI
export OPENAI_API_KEY="sk-..."
git pulse

# DeepSeek
export GITPULSE_BASE_URL="https://api.deepseek.com/v1"
export GITPULSE_API_KEY="sk-..."
export GITPULSE_MODEL="deepseek-chat"
git pulse

# 本地 Ollama（无需 API Key，代码不出本机）
export GITPULSE_BASE_URL="http://localhost:11434/v1"
export GITPULSE_MODEL="qwen2.5-coder:7b"
git pulse
```

### 3. 使用配置文件（可选）

创建 `~/.config/gitpulse/config.toml`：

```toml
api_key = "your-gemini-api-key"
base_url = "https://generativelanguage.googleapis.com/v1beta/openai"
model = "gemini-2.5-flash"
limit = 20
max_diff_chars = 12000
concurrency = 3
language = "zh-CN"
# output_file = "./gitpulse-summary.md"
```

---

## 常用用法

```bash
# 启动实时监控 TUI（默认展示最近 20 条 commit）
git pulse

# 同时将总结自动同步持久化到本地 Markdown（或 .json）文件
git pulse --output ./commit-notes.md
git pulse -o ./commit-notes.json

# 指定其他仓库路径或条数
git pulse --repo /path/to/repo --limit 20

# 非交互单次模式（直接输出到终端并导出，适合脚本/周报）
git pulse --no-tui -o ./weekly.md

# 无 API Key 离线体验（Mock 模式）
git pulse --mock-ai
```

---

## TUI 快捷键

| 按键 | 功能 |
| :--- | :--- |
| `↑` / `↓` 或 `j` / `k` | 上下选择 commit |
| `g` / `G` | 跳到顶部 / 底部 |
| `s` | 切换时间顺序（最新在前 ↔ 最早在前） |
| `r` | 重新生成当前 commit 的 AI 总结 |
| `f` | 切换是否仅看主干（`--first-parent`） |
| `e` | 立即导出持久化到本地文件 |
| `q` / `Ctrl+C` | 退出 |
