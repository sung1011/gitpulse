package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) renderCatchUpModal(width, height int) string {
	boxW := min(width-8, 86)
	if boxW < 52 {
		boxW = 52
	}
	innerW := boxW - 6

	title := fmt.Sprintf("☀ Catch-Up 简报 · 自 %s 起共 %d 条新提交",
		m.catchUpSince.Format("01-02 15:04"), m.catchUpCount)

	var lines []string
	lines = append(lines, pickerTitleStyle.Render(title))
	lines = append(lines, badgeDimStyle.Render(strings.Repeat("─", innerW)))

	if m.catchUpLoading {
		loadingText := fmt.Sprintf("%s 正在汇总 %d 条新提交生成 Catch-Up 简报…", m.spinner.View(), m.catchUpCount)
		lines = append(lines, "", "  "+pendingIconStyle.Render(loadingText), "")
	} else {
		lines = append(lines, m.catchUpViewport.View())
	}
	lines = append(lines, "")

	status := ""
	if m.statusMsg != "" {
		status = m.renderStatusLine() + "\n"
	}
	footer := "↑/↓ j/k 滚动  •  r 刷新简报  •  y 复制简报  •  Esc / c / Enter 关闭"
	lines = append(lines, status+footerStyle.Render(footer))

	box := pickerBoxStyle.Width(boxW).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) buildCatchUpBody() string {
	if m.catchUpLoading {
		return ""
	}
	wrapW := m.catchUpViewport.Width
	if wrapW < 20 {
		wrapW = 46
	}
	if m.catchUpErr != "" {
		return "\n  " + errIconStyle.Render(wrapText("生成 Catch-Up 简报失败: "+m.catchUpErr, wrapW-2))
	}
	if strings.TrimSpace(m.catchUpContent) == "" {
		return "\n  " + badgeDimStyle.Render("暂无简报内容")
	}
	return wrapText(m.catchUpContent, wrapW)
}

func (m Model) renderRepoPicker(width, height int) string {
	order := m.pickerOrder()
	boxW := min(width-6, 92)
	if boxW < 56 {
		boxW = 56
	}
	innerW := boxW - 6

	var lines []string
	lines = append(lines, pickerTitleStyle.Render("切换监控仓库（按未读与风险优先）"))
	lines = append(lines, badgeDimStyle.Render(strings.Repeat("─", innerW)))

	summaryW := innerW - 38
	if summaryW < 12 {
		summaryW = 12
	}

	for rowIdx, repoIdx := range order {
		r := m.repos[repoIdx]
		isSelected := rowIdx == m.pickerCursor

		badgePlain := "[已读]"
		badgeStyled := badgeDimStyle.Render("[已读]")
		if r.UnreadCount > 0 {
			if r.UnreadHighRisk {
				badgePlain = fmt.Sprintf("[⚠ +%d]", r.UnreadCount)
				badgeStyled = riskHighStyle.Render(badgePlain)
			} else {
				badgePlain = fmt.Sprintf("[● +%d]", r.UnreadCount)
				badgeStyled = okIconStyle.Render(badgePlain)
			}
		} else if repoIdx == m.activeIdx {
			if r.IsPrimary {
				badgePlain = "[主仓]"
			} else {
				badgePlain = "[当前]"
			}
			badgeStyled = sectionTitleStyle.Render(badgePlain)
		} else if r.IsPrimary {
			badgePlain = "[主仓]"
			badgeStyled = authorStyle.Render(badgePlain)
		}

		latestText := "（暂无提交）"
		relTime := "-"
		if len(r.Commits) > 0 {
			latest := r.Commits[0]
			for _, c := range r.Commits {
				if c.Date.After(latest.Date) {
					latest = c
				}
			}
			relTime = formatRelativeTime(latest.Date)
			if rec, ok := r.Records[latest.Hash]; ok && rec.Brief != "" {
				prefix := ""
				if rec.ChangeType != "" {
					prefix = "[" + rec.ChangeType + "] "
				}
				latestText = prefix + rec.Brief
			} else {
				latestText = latest.Subject
			}
		}

		badgeCol := padOrTruncate(badgePlain, 8)
		nameCol := padOrTruncate(r.Name, 11)
		branchCol := padOrTruncate("("+r.Branch+")", 10)
		timeCol := padOrTruncate(relTime, 6)
		sumCol := padOrTruncate(latestText, summaryW)

		if isSelected {
			plain := fmt.Sprintf("▶ %s %s %s %s %s", badgeCol, nameCol, branchCol, timeCol, sumCol)
			lines = append(lines, selectedRowStyle.Width(innerW).Render(plain))
		} else {
			padAfterBadge := strings.Repeat(" ", max(1, 8-lipgloss.Width(badgePlain)))
			line := fmt.Sprintf("  %s%s %s %s %s %s",
				badgeStyled,
				padAfterBadge,
				sectionTitleStyle.Render(nameCol),
				badgeDimStyle.Render(branchCol),
				timeStyle.Render(timeCol),
				normalRowStyle.Render(sumCol),
			)
			lines = append(lines, line)
		}
	}

	lines = append(lines, "")
	primaryName := m.repos[0].Name
	lines = append(lines, footerStyle.Render(fmt.Sprintf("↑/↓ j/k 选择  •  Enter 切换  •  0 All时间轴  •  1 回 %s  •  ? 帮助  •  Esc 关闭", primaryName)))

	box := pickerBoxStyle.Width(boxW).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

type helpItem struct {
	key  string
	desc string
}

func (m Model) renderHelpModal(width, height int) string {
	var title string
	var items []helpItem

	switch {
	case m.catchUpMode:
		title = "快捷键帮助 · Catch-Up 跨仓简报"
		items = []helpItem{
			{"↑ / ↓  或  j / k", "上下滚动简报内容"},
			{"g / G", "跳到顶部 / 底部"},
			{"r", "基于最新 AI 摘要重新生成本简报"},
			{"y", "一键复制简报到剪贴板"},
			{"Esc / c / Enter / q", "关闭简报并返回主列表"},
		}
	case m.pickerMode:
		title = "快捷键帮助 · 仓库切换浮层"
		items = []helpItem{
			{"↑ / ↓  或  j / k", "上下选择监控仓库"},
			{"Enter", "切换到当前选中的仓库并清零未读"},
			{"0 / 1", "切到 0 All 全局时间轴 / 一键回主仓"},
			{"Esc / p / q", "关闭选仓浮层，返回当前仓库"},
			{"?", "打开 / 关闭本帮助窗口"},
		}
	case m.detailMode:
		title = "快捷键帮助 · 全屏 Commit 详情与彩色 Diff"
		items = []helpItem{
			{"↑ / ↓  或  j / k", "逐行上下滚动 Diff"},
			{"u / d  或  PgUp / PgDn", "上下翻页"},
			{"g / G", "跳到顶部 / 底部"},
			{"a", "输入自定义 Prompt 向 AI 追问本 commit 相关问题（支持多轮上下文）"},
			{"w", "切换 Diff 长行自动换行（开 / 关）"},
			{"y / Y", "复制当前 commit AI 摘要 / 复制最新 AI 追问回答"},
			{"r", "重新生成当前 commit 的 AI 总结"},
			{"Esc / Enter / q", "关闭详情页，返回主列表"},
			{"?", "打开 / 关闭本帮助窗口"},
		}
	default:
		title = "快捷键帮助 · 主列表视图"
		items = []helpItem{
			{"↑ / ↓  或  j / k", "上下选择 commit"},
			{"u / d", "上下半页翻页"},
			{"g / G", "跳到列表顶部 / 底部"},
			{"Enter", "展开全屏详情页（完整文件清单 + 彩色 Diff）"},
			{"/", "实时模糊搜索（仓库 / 摘要 / 原始消息 / 作者 / 类型 / 风险）"},
			{"Esc", "清除当前搜索过滤条件"},
			{"y", "一键复制当前 commit 的 AI 摘要到剪贴板"},
			{"c", "打开 Catch-Up 跨仓简报（上次查看后或最近 24 小时）"},
			{"s", "切换时间顺序（最新在前 ↔ 最早在前）"},
			{"f", "切换是否仅看主干（--first-parent）"},
			{"r / R", "重新总结当前 commit / 重新总结列表全部 commit"},
			{"P", "对当前仓库执行 git pull 并自动刷新总结"},
			{"F", "手动执行 git fetch 立即检查远端更新"},
			{"e", "导出持久化当前列表到本地 Markdown / JSON 文件"},
		}
		if len(m.repos) > 1 {
			items = append(items,
				helpItem{"0", "切换到 0 All 跨仓全局时间轴"},
				helpItem{"Tab / Shift+Tab", "切换下一个 / 上一个仓库标签页（也支持 ] / [）"},
				helpItem{"1 ~ 9", "直接跳转到对应序号的仓库标签页"},
				helpItem{"n", "一键直达下一个有未读更新的仓库（高风险优先）"},
				helpItem{"p", "弹出仓库切换浮层（预览所有仓库最新摘要）"},
			)
		}
		items = append(items,
			helpItem{"?", "打开 / 关闭本帮助窗口"},
			helpItem{"q / Ctrl+C", "退出 GitPulse"},
		)
	}

	boxW := min(width-6, 78)
	if boxW < 52 {
		boxW = 52
	}
	innerW := boxW - 6

	var lines []string
	lines = append(lines, pickerTitleStyle.Render(title))
	lines = append(lines, badgeDimStyle.Render(strings.Repeat("─", innerW)))

	keyW := 22
	descW := innerW - keyW - 2
	if descW < 16 {
		descW = 16
	}
	for _, it := range items {
		k := hashStyle.Render(padOrTruncate(it.key, keyW))
		d := normalRowStyle.Render(padOrTruncate(it.desc, descW))
		lines = append(lines, fmt.Sprintf(" %s  %s", k, d))
	}

	lines = append(lines, "")
	lines = append(lines, footerStyle.Render("按 ? / Esc / Enter / q 关闭帮助"))

	box := pickerBoxStyle.Width(boxW).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}
