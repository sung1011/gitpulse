package tui

import (
	"fmt"
	"path/filepath"
	"strings"
)

// View renders the header, commit list, detail panel, and keybinding footer.
func (m Model) View() string {
	w := m.width
	if w < 60 {
		w = 60
	}
	h := m.height
	if h < 18 {
		h = 18
	}

	var sections []string

	// 1. Header bar.
	orderTag := "最新在前"
	if m.chronological {
		orderTag = "最早在前"
	}
	repoName := filepath.Base(m.opts.RepoRoot)
	headerText := fmt.Sprintf(" GitPulse · %s (%s)  |  %s  |  %s  |  %s",
		repoName,
		m.branch,
		m.opts.ModelName,
		orderTag,
		badgeLiveStyle.Render("● LIVE"),
	)
	sections = append(sections, headerStyle.Width(w).Render(headerText))

	// 2. Layout budget: header(1) + detailBox(9) + status(1) + footer(1) + gaps(2) = 14
	detailHeight := 9
	listHeight := h - detailHeight - 5
	if listHeight < 5 {
		listHeight = 5
	}

	sections = append(sections, m.renderList(w, listHeight))
	sections = append(sections, m.renderDetail(w, detailHeight))

	// 3. Status line & footer.
	statusLine := ""
	if m.statusMsg != "" {
		if m.statusErr {
			statusLine = " " + statusErrorStyle.Render("✗ "+m.statusMsg)
		} else {
			statusLine = " " + statusSuccessStyle.Render("• "+m.statusMsg)
		}
	}
	sections = append(sections, statusLine)

	exportHint := "e 导出本地文件"
	if m.opts.OutputFile != "" {
		exportHint = fmt.Sprintf("e 同步到 %s", filepath.Base(m.opts.OutputFile))
	}
	footer := fmt.Sprintf("↑/↓ j/k 移动  •  s 切换时间顺序  •  r 重新总结  •  f 仅主干  •  %s  •  q 退出", exportHint)
	sections = append(sections, footerStyle.Render(footer))

	return strings.Join(sections, "\n")
}

func (m Model) renderList(width, maxRows int) string {
	if len(m.commits) == 0 {
		return normalRowStyle.Render("\n  （当前仓库暂无 commit，提交或拉取新 commit 后将自动刷新）\n")
	}

	// Determine visible slice around cursor.
	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	end := min(len(m.commits), start+maxRows)

	// Column widths: icon(2) + time(12) + hash(8) + author(12) + gaps(6) = 40
	summaryWidth := width - 42
	if summaryWidth < 16 {
		summaryWidth = 16
	}

	var rows []string
	for i := start; i < end; i++ {
		c := m.commits[i]
		isSelected := i == m.cursor

		icon := okIconStyle.Render("✓")
		summary := ""
		if rec, ok := m.records[c.Hash]; ok && rec.Brief != "" {
			summary = rec.Brief
		} else if m.pending[c.Hash] {
			icon = m.spinner.View()
			summary = "AI 总结中… (" + c.Subject + ")"
		} else if errMsg, ok := m.errors[c.Hash]; ok {
			icon = errIconStyle.Render("✗")
			summary = "失败: " + errMsg
		} else {
			icon = badgeDimStyle.Render("○")
			summary = c.Subject
		}

		timeCol := padOrTruncate(c.Date.Format("01-02 15:04"), 11)
		hashCol := padOrTruncate(c.ShortHash, 7)
		authorCol := padOrTruncate(c.Author, 11)
		sumCol := padOrTruncate(summary, summaryWidth)

		if isSelected {
			plain := fmt.Sprintf(" %s %s  %s  %s  %s", "▶", timeCol, hashCol, authorCol, sumCol)
			rows = append(rows, selectedRowStyle.Width(width).Render(plain))
		} else {
			line := fmt.Sprintf(" %s %s  %s  %s  %s",
				icon,
				timeStyle.Render(timeCol),
				hashStyle.Render(hashCol),
				authorStyle.Render(authorCol),
				normalRowStyle.Render(sumCol),
			)
			rows = append(rows, line)
		}
	}

	// Pad remaining rows so layout stays stable.
	for len(rows) < maxRows {
		rows = append(rows, "")
	}

	return strings.Join(rows, "\n")
}

func (m Model) renderDetail(width, maxHeight int) string {
	innerWidth := width - 4
	if innerWidth < 40 {
		innerWidth = 40
	}

	if len(m.commits) == 0 || m.cursor < 0 || m.cursor >= len(m.commits) {
		return detailBoxStyle.Width(width - 2).Render("暂无选中提交")
	}

	c := m.commits[m.cursor]
	var lines []string

	lines = append(lines, fmt.Sprintf("%s %s  %s",
		sectionTitleStyle.Render(c.ShortHash),
		padOrTruncate(c.Subject, innerWidth-24),
		badgeDimStyle.Render(c.Date.Format("2006-01-02 15:04")),
	))

	if rec, ok := m.records[c.Hash]; ok {
		lines = append(lines, sectionTitleStyle.Render("AI 总结: ")+rec.Brief)
		for _, d := range rec.Details {
			lines = append(lines, "  • "+d)
		}
		if rec.FilesStat != "" {
			statLines := strings.Split(rec.FilesStat, "\n")
			lastLine := statLines[len(statLines)-1]
			lines = append(lines, badgeDimStyle.Render("变更统计: "+strings.TrimSpace(lastLine)))
		}
	} else if m.pending[c.Hash] {
		lines = append(lines, pendingIconStyle.Render("正在调用 AI 生成此 commit 的简要总结…"))
	} else if errMsg, ok := m.errors[c.Hash]; ok {
		lines = append(lines, errIconStyle.Render("AI 总结失败: "+errMsg+"（按 r 重试）"))
	} else {
		lines = append(lines, badgeDimStyle.Render("尚未生成 AI 总结（按 r 触发生成）"))
	}

	// Trim to fit detail box height.
	maxContentLines := maxHeight - 2
	if maxContentLines < 3 {
		maxContentLines = 3
	}
	if len(lines) > maxContentLines {
		lines = lines[:maxContentLines]
	}
	for len(lines) < maxContentLines {
		lines = append(lines, "")
	}

	return detailBoxStyle.Width(width - 2).Render(strings.Join(lines, "\n"))
}
