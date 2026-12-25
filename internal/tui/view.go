package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sung1011/gitpulse/internal/git"
)

// View renders either the fullscreen commit detail/diff viewport or the main list+detail dashboard.
func (m Model) View() string {
	w := m.width
	if w < 60 {
		w = 60
	}
	h := m.height
	if h < 18 {
		h = 18
	}

	if m.detailMode {
		return m.renderFullscreenDetail(w)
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

	// 2. Optional search / filter bar.
	visible := m.visibleCommits()
	extraBarHeight := 0
	if m.searching || m.filterQuery != "" {
		extraBarHeight = 1
		countBadge := badgeDimStyle.Render(fmt.Sprintf(" (%d/%d)", len(visible), len(m.commits)))
		if m.searching {
			sections = append(sections, searchBarStyle.Width(w).Render(m.searchInput.View()+countBadge))
		} else {
			sections = append(sections, searchBarStyle.Width(w).Render(
				fmt.Sprintf("过滤: %s%s  %s", m.filterQuery, countBadge, badgeDimStyle.Render("(按 / 编辑，Esc 清除)")),
			))
		}
	}

	// 3. Layout budget: header(1) + searchBar(0|1) + detailBox(9) + status(1) + footer(1) + gaps
	detailHeight := 9
	listHeight := h - detailHeight - 5 - extraBarHeight
	if listHeight < 4 {
		listHeight = 4
	}

	sections = append(sections, m.renderList(visible, w, listHeight))
	sections = append(sections, m.renderDetail(visible, w, detailHeight))

	// 4. Status line & footer.
	sections = append(sections, m.renderStatusLine())

	exportHint := "e 导出"
	if m.opts.OutputFile != "" {
		exportHint = fmt.Sprintf("e 同步 %s", filepath.Base(m.opts.OutputFile))
	}
	footer := fmt.Sprintf("j/k u/d 移动翻页 • Enter Diff • / 搜索 • y 复制 • s 排序 • r/R 重总结/全部 • f 主干 • %s • q 退出", exportHint)
	sections = append(sections, footerStyle.Render(footer))

	return strings.Join(sections, "\n")
}

func (m Model) renderStatusLine() string {
	if m.statusMsg == "" {
		return ""
	}
	if m.statusErr {
		return " " + statusErrorStyle.Render("✗ "+m.statusMsg)
	}
	return " " + statusSuccessStyle.Render("• "+m.statusMsg)
}

func (m Model) renderList(visible []git.Commit, width, maxRows int) string {
	if len(m.commits) == 0 {
		return normalRowStyle.Render("\n  （当前仓库暂无 commit，提交或拉取新 commit 后将自动刷新）\n")
	}
	if len(visible) == 0 {
		return normalRowStyle.Render(fmt.Sprintf("\n  （没有匹配 %q 的 commit，按 Esc 清除过滤）\n", m.filterQuery))
	}

	// Determine visible slice around cursor.
	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	end := min(len(visible), start+maxRows)

	// Column widths: icon(2) + time(11) + hash(7) + author(10) + type(8) + gaps(10) = 48
	summaryWidth := width - 50
	if summaryWidth < 16 {
		summaryWidth = 16
	}

	var rows []string
	for i := start; i < end; i++ {
		c := visible[i]
		isSelected := i == m.cursor

		icon := okIconStyle.Render("✓")
		changeType := ""
		riskLevel := ""
		summary := ""
		if rec, ok := m.records[c.Hash]; ok && rec.Brief != "" {
			changeType = rec.ChangeType
			riskLevel = rec.RiskLevel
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
		authorCol := padOrTruncate(c.Author, 10)

		riskPrefixPlain := ""
		riskPrefixStyled := ""
		switch riskLevel {
		case "high":
			riskPrefixPlain = "[⚠HIGH] "
			riskPrefixStyled = riskHighStyle.Render("⚠HIGH") + " "
		case "medium":
			riskPrefixPlain = "[!MED] "
			riskPrefixStyled = riskMedStyle.Render("!MED") + " "
		}

		availSum := summaryWidth - len(riskPrefixPlain)
		if availSum < 8 {
			availSum = 8
		}
		sumCol := padOrTruncate(summary, availSum)

		if isSelected {
			typeColPlain := padOrTruncate(changeType, 8)
			if changeType == "" {
				typeColPlain = padOrTruncate("-", 8)
			}
			plain := fmt.Sprintf(" %s %s  %s  %s  %s  %s%s", "▶", timeCol, hashCol, authorCol, typeColPlain, riskPrefixPlain, sumCol)
			rows = append(rows, selectedRowStyle.Width(width).Render(plain))
		} else {
			line := fmt.Sprintf(" %s %s  %s  %s  %s  %s%s",
				icon,
				timeStyle.Render(timeCol),
				hashStyle.Render(hashCol),
				authorStyle.Render(authorCol),
				renderTypeBadge(changeType),
				riskPrefixStyled,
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

func (m Model) renderDetail(visible []git.Commit, width, maxHeight int) string {
	innerWidth := width - 4
	if innerWidth < 40 {
		innerWidth = 40
	}

	if len(visible) == 0 || m.cursor < 0 || m.cursor >= len(visible) {
		return detailBoxStyle.Width(width - 2).Render("暂无选中提交")
	}

	c := visible[m.cursor]
	var lines []string

	lines = append(lines, fmt.Sprintf("%s %s  %s",
		sectionTitleStyle.Render(c.ShortHash),
		padOrTruncate(c.Subject, innerWidth-24),
		badgeDimStyle.Render(c.Date.Format("2006-01-02 15:04")),
	))

	if rec, ok := m.records[c.Hash]; ok {
		badgeLine := sectionTitleStyle.Render("AI 总结: ")
		if rec.ChangeType != "" {
			badgeLine += "[" + renderTypeBadge(rec.ChangeType) + "] "
		}
		if rb := renderRiskBadge(rec.RiskLevel); rb != "" {
			badgeLine += rb + " "
			if rec.RiskReason != "" {
				badgeLine += badgeDimStyle.Render("("+rec.RiskReason+") ")
			}
		}
		lines = append(lines, badgeLine+rec.Brief)
		for _, d := range rec.Details {
			lines = append(lines, "  • "+d)
		}
		if rec.FilesStat != "" {
			statLines := strings.Split(rec.FilesStat, "\n")
			lastLine := statLines[len(statLines)-1]
			lines = append(lines, badgeDimStyle.Render("变更统计: "+strings.TrimSpace(lastLine)+"  (按 Enter 查看完整文件与彩色 Diff)"))
		}
	} else if m.pending[c.Hash] {
		lines = append(lines, pendingIconStyle.Render("正在调用 AI 生成此 commit 的简要总结…"))
	} else if errMsg, ok := m.errors[c.Hash]; ok {
		lines = append(lines, errIconStyle.Render("AI 总结失败: "+errMsg+"（按 r 重试）"))
	} else {
		lines = append(lines, badgeDimStyle.Render("尚未生成 AI 总结（按 r 触发生成，按 Enter 查看完整 Diff）"))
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

func (m Model) renderFullscreenDetail(width int) string {
	c := m.detailCommit
	scrollPct := int(m.detailViewport.ScrollPercent() * 100)
	headerText := fmt.Sprintf(" Commit 详情 · %s  |  %s  |  %s  |  %d%%",
		c.ShortHash,
		c.Author,
		c.Date.Format("2006-01-02 15:04:05"),
		scrollPct,
	)

	footer := "↑/↓ j/k 滚动  •  PgUp/PgDn u/d 翻页  •  g/G 顶/底  •  y 复制摘要  •  r 重总结  •  Esc/Enter 返回列表"
	return strings.Join([]string{
		headerStyle.Width(width).Render(headerText),
		m.detailViewport.View(),
		m.renderStatusLine(),
		footerStyle.Render(footer),
	}, "\n")
}

func (m Model) buildFullDetailContent() string {
	c := m.detailCommit
	var b strings.Builder

	fmt.Fprintf(&b, "%s %s\n", sectionTitleStyle.Render("Commit:"), c.Hash)
	fmt.Fprintf(&b, "%s %s <%s>\n", sectionTitleStyle.Render("Author:"), c.Author, c.Date.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "\n%s\n%s\n", sectionTitleStyle.Render("原始提交信息:"), c.RawMessage())

	b.WriteString("\n" + sectionTitleStyle.Render("AI 总结:") + "\n")
	if rec, ok := m.records[c.Hash]; ok {
		if rec.ChangeType != "" || rec.RiskLevel != "" {
			meta := "  分类: " + renderTypeBadge(rec.ChangeType)
			if rb := renderRiskBadge(rec.RiskLevel); rb != "" {
				meta += "  风险: " + rb
				if rec.RiskReason != "" {
					meta += " (" + rec.RiskReason + ")"
				}
			} else {
				meta += "  风险: " + badgeDimStyle.Render("low")
			}
			b.WriteString(meta + "\n")
		}
		fmt.Fprintf(&b, "  %s (%s)\n", rec.Brief, rec.Model)
		for _, d := range rec.Details {
			fmt.Fprintf(&b, "  • %s\n", d)
		}
	} else if m.pending[c.Hash] {
		b.WriteString("  " + pendingIconStyle.Render("正在调用 AI 生成总结…") + "\n")
	} else if errMsg, ok := m.errors[c.Hash]; ok {
		b.WriteString("  " + errIconStyle.Render("失败: "+errMsg+"（按 r 重试）") + "\n")
	} else {
		b.WriteString("  " + badgeDimStyle.Render("暂无摘要（按 r 生成）") + "\n")
	}

	if m.detailLoading {
		b.WriteString("\n" + pendingIconStyle.Render("正在加载完整文件清单与 Diff…") + "\n")
		return b.String()
	}
	if m.detailErr != "" {
		b.WriteString("\n" + errIconStyle.Render("加载 Diff 失败: "+m.detailErr) + "\n")
		return b.String()
	}

	if m.detailDiff.Stat != "" {
		b.WriteString("\n" + sectionTitleStyle.Render("变更文件清单 (--stat):") + "\n")
		b.WriteString(m.detailDiff.Stat + "\n")
	}

	if m.detailDiff.Diff != "" {
		b.WriteString("\n" + sectionTitleStyle.Render("彩色 Diff:") + "\n")
		b.WriteString(colorizeDiff(m.detailDiff.Diff) + "\n")
		if m.detailDiff.Truncated {
			b.WriteString("\n" + badgeDimStyle.Render(fmt.Sprintf("（Diff 过长，已截断显示前 %d 字符 / 共 %d 字符）",
				len([]rune(m.detailDiff.Diff)), m.detailDiff.OriginalLen)) + "\n")
		}
	} else {
		b.WriteString("\n" + badgeDimStyle.Render("（无文本 Diff 内容）") + "\n")
	}

	return b.String()
}

func colorizeDiff(diff string) string {
	lines := strings.Split(diff, "\n")
	colored := make([]string, len(lines))
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git"),
			strings.HasPrefix(line, "index "),
			strings.HasPrefix(line, "--- "),
			strings.HasPrefix(line, "+++ "):
			colored[i] = diffHeaderStyle.Render(line)
		case strings.HasPrefix(line, "@@"):
			colored[i] = diffHunkStyle.Render(line)
		case strings.HasPrefix(line, "+"):
			colored[i] = diffAddStyle.Render(line)
		case strings.HasPrefix(line, "-"):
			colored[i] = diffDelStyle.Render(line)
		default:
			colored[i] = line
		}
	}
	return strings.Join(colored, "\n")
}
