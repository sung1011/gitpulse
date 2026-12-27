# GitPulse

一个轻量的终端 Git 实时监控与 AI 摘要工具（Go + Bubble Tea + JSON）。

- **实时监听新提交与拉取**：无侵入监听 `.git/logs/HEAD`，每次 `git commit`、`git pull`、`git merge`、`git rebase` 自动触发异步 AI 总结（不冲突 `husky` 等项目 Hooks）。
- **最近 20 条时间线视图**：在终端分栏展示最近 20 条 commit 的时间、作者与 AI 一句话总结，支持一键切换正序/倒序与查看改动要点。
- **本地持久化与导出**：自动以 JSON 文件缓存当前列表的 AI 总结（默认 `~/.local/share/gitpulse/gitpulse.json`，不重复消耗 Token），并支持自动同步或一键导出到本地 Markdown / JSON 文件。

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

## 配置 AI 模型（默认支持 New API）

`gitpulse` 默认对接 **New API**（OpenAI 兼容接口，默认模型 `gemini-2.5-flash`），只需设置你的 New API 地址和令牌即可开箱即用：

### 1. 使用 New API（推荐 / 默认）

```bash
export NEWAPI_BASE_URL="https://你的-newapi-域名"   # 写不写 /v1 都会自动兼容
export NEWAPI_API_KEY="sk-你的-newapi-令牌"
export NEWAPI_MODEL="gemini-2.5-flash"             # 可改为你在 New API 上配置的任意模型名
git pulse
```

> 如果是本机自建的 New API（默认端口 `3000`），`NEWAPI_BASE_URL` 默认就是 `http://localhost:3000/v1`，只需设置 `NEWAPI_API_KEY` 即可。

### 2. 使用配置文件（推荐长期使用）

可直接复制仓库里的模板文件 `config.example.yaml` 到 `~/.config/gitpulse/config.yaml`：

```bash
mkdir -p ~/.config/gitpulse
cp config.example.yaml ~/.config/gitpulse/config.yaml
chmod 600 ~/.config/gitpulse/config.yaml
```

文件内容示例：

```yaml
base_url: "https://你的-newapi-域名/v1"
api_key: "sk-你的-newapi-令牌"
model: "gemini-2.5-flash"
limit: 20
max_diff_chars: 12000
concurrency: 3
language: "zh-CN"
# output_file: "./gitpulse-summary.md"
```

### 3. 其他 OpenAI 兼容模型（Gemini 直连 / OpenAI / DeepSeek / 本地 Ollama）

```bash
# Gemini 官方直连
export GEMINI_API_KEY="AIza..."
git pulse

# OpenAI 官方直连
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

# 生成跨仓「早安 Catch-Up」简报（上次查看后或最近 24 小时）
git pulse --catchup

# 无 API Key 离线体验（Mock 模式）
git pulse --mock-ai
```

---

## TUI 快捷键

| 按键 | 功能 |
| :--- | :--- |
| `↑` / `↓` 或 `j` / `k` | 上下选择 commit（详情页与简报内为上下滚动） |
| `u` / `d` | 上下半页翻页（列表页与详情页通用） |
| `Enter` | 展开全屏详情页（滚动查看完整改动文件清单与彩色 Diff，按 `w` 切换自动换行） |
| `a` | 在 Commit 详情页输入自定义 Prompt 追问 AI 其他关心的问题（支持多轮追问、`↑`/`↓` 历史回溯、`Y` 复制回答） |
| `/` | 实时模糊搜索过滤（支持仓库名、AI 摘要、原始消息、作者、类型、风险） |
| `y` | 一键复制当前 commit 摘要（或在简报浮层中复制整份简报）到剪贴板 |
| `c` | 打开 Catch-Up 跨仓简报（启动有新提交自动汇总，简报内按 `r` 刷新） |
| `g` / `G` | 跳到顶部 / 底部 |
| `s` | 切换时间顺序（最新在前 ↔ 最早在前） |
| `r` | 重新生成当前 commit 的 AI 总结（在简报中为刷新简报） |
| `R` | 重新生成当前列表中全部 commit 的 AI 总结 |
| `P` | 对当前仓库执行 `git pull`，拉取完成后自动刷新列表与 AI 总结 |
| `F` | 手动执行 `git fetch` 立即检查所有监控仓库的远端更新 |
| `0` | 切换到 `0 All` 跨仓全局时间轴（合并展示所有监控仓库提交，支持 `e` 导出合并视图） |
| `Tab` / `Shift+Tab` | 切换下一个 / 上一个仓库标签页（也支持 `]` / `[`） |
| `1` ~ `9` | 直接跳转到对应序号的仓库标签页 |
| `n` | 一键跳转到下一个有未读更新的仓库（高风险优先） |
| `p` | 弹出仓库切换浮层（按未读与风险排序并预览最新摘要） |
| `f` | 切换是否仅看主干（`--first-parent`） |
| `e` | 立即导出持久化到本地文件 |
| `Esc` | 清除搜索过滤 / 从详情页、简报、选仓浮层或帮助窗口返回 |
| `?` | 打开 / 关闭当前界面的快捷键帮助 |
| `q` / `Ctrl+C` | 退出（自动记录本次查看时间供下次自动 Catch-Up） |
