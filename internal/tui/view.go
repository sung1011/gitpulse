package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// View renders modals (help / Catch-Up / Repo Picker), fullscreen diff, or the commit list dashboard.
func (m Model) View() string {
	w := m.width
	if w < 60 {
		w = 60
	}
	h := m.height
	if h < 18 {
		h = 18
	}

	if m.helpMode {
		return m.renderHelpModal(w, h)
	}
	if m.catchUpMode {
		return m.renderCatchUpModal(w, h)
	}
	if m.pickerMode {
		return m.renderRepoPicker(w, h)
	}
	if m.detailMode {
		return m.renderFullscreenDetail(w)
	}

	r := m.activeRepo()
	if r == nil {
		return ""
	}

	var sections []string

	// 1. Header bar.
	sections = append(sections, m.renderHeader(r, w))

	// 2. Multi-repo Tab bar with virtual "0 All" tab (hidden in single-repo mode).
	extraBarHeight := 0
	if len(m.repos) > 1 {
		extraBarHeight++
		sections = append(sections, m.renderTabBar(w))
	}

	// 3. Remote update banner when active repo (or any repo on All tab) is pulling or behind upstream.
	if m.isAllTab() {
		if totalBehind := m.totalRemoteBehind(); totalBehind > 0 {
			extraBarHeight++
			sections = append(sections, remoteBannerStyle.Width(w).Render(
				fmt.Sprintf("↓ 跨仓检测到 %d 个远端新提交尚未拉取  —  切到对应 Tab 按 P 执行 git pull，按 F 刷新", totalBehind),
			))
		}
	} else if r.Pulling || r.Remote.Behind > 0 {
		extraBarHeight++
		sections = append(sections, m.renderRemoteBanner(r, w))
	}

	// 4. Optional search / filter bar.
	visible := m.visibleItems()
	totalCount := len(m.allItems())
	if m.searching || m.filterQuery != "" {
		extraBarHeight++
		countBadge := badgeDimStyle.Render(fmt.Sprintf(" (%d/%d)", len(visible), totalCount))
		if m.searching {
			sections = append(sections, searchBarStyle.Width(w).Render(m.searchInput.View()+countBadge))
		} else {
			sections = append(sections, searchBarStyle.Width(w).Render(
				fmt.Sprintf("过滤: %s%s  %s", m.filterQuery, countBadge, badgeDimStyle.Render("(按 / 编辑，Esc 清除)")),
			))
		}
	}

	// 5. Layout budget: header(1) + tabBar(0|1) + remoteBanner(0|1) + searchBar(0|1) + detailBox(9) + status(1) + footer(1) + gaps
	detailHeight := 9
	listHeight := h - detailHeight - 5 - extraBarHeight
	if listHeight < 4 {
		listHeight = 4
	}

	sections = append(sections, m.renderList(visible, w, listHeight))
	sections = append(sections, m.renderDetail(visible, w, detailHeight))

	// 6. Status line & footer.
	sections = append(sections, m.renderStatusLine())

	exportHint := "e 导出"
	if m.opts.OutputFile != "" {
		exportHint = fmt.Sprintf("e 同步 %s", filepath.Base(m.opts.OutputFile))
	}
	multiHint := ""
	if len(m.repos) > 1 {
		multiHint = " • 0/Tab 切仓"
	}
	footer := fmt.Sprintf("j/k 翻页 • Enter Diff • / 搜索 • c 简报 • P 拉取 • r/R 重总结%s • %s • ? 帮助 • q 退出", multiHint, exportHint)
	sections = append(sections, footerStyle.Render(footer))

	return strings.Join(sections, "\n")
}

func (m Model) totalRemoteBehind() int {
	sum := 0
	for _, r := range m.repos {
		sum += r.Remote.Behind
	}
	return sum
}

func (m Model) renderRemoteBanner(r *repoState, width int) string {
	if r.Pulling {
		return remoteBannerStyle.Width(width).Render(fmt.Sprintf("%s 正在为 %s 执行 git pull…", m.spinner.View(), r.Name))
	}
	upstream := r.Remote.Upstream
	if upstream == "" {
		upstream = "remote"
	}
	text := fmt.Sprintf("↓ 远端 %s 有 %d 个新提交尚未拉取  —  按 P 执行 git pull，按 F 刷新远端状态", upstream, r.Remote.Behind)
	return remoteBannerStyle.Width(width).Render(text)
}

func (m Model) renderHeader(r *repoState, width int) string {
	orderTag := "最新"
	if m.chronological {
		orderTag = "最早"
	}
	title := fmt.Sprintf("%s (%s)", r.Name, r.Branch)
	remoteTag := ""
	if m.isAllTab() {
		title = fmt.Sprintf("All · 跨仓时间轴 (%d repos)", len(m.repos))
		if b := m.totalRemoteBehind(); b > 0 {
			remoteTag = fmt.Sprintf(" | ↓%d 待拉取", b)
		}
	} else {
		if r.Pulling {
			remoteTag = " | ⟳ PULLING"
		} else if r.Remote.Behind > 0 {
			remoteTag = fmt.Sprintf(" | ↓%d 待拉取", r.Remote.Behind)
		}
	}
	avail := width - 2

	candidates := []string{
		fmt.Sprintf("GitPulse · %s | %s | %s | %s%s", title, m.opts.ModelName, orderTag, badgeLiveStyle.Render("● LIVE"), remoteTag),
		fmt.Sprintf("GitPulse · %s | %s | %s%s", title, m.opts.ModelName, badgeLiveStyle.Render("● LIVE"), remoteTag),
		fmt.Sprintf("GitPulse · %s | %s%s", title, badgeLiveStyle.Render("● LIVE"), remoteTag),
		fmt.Sprintf("%s%s", title, remoteTag),
	}

	left := candidates[len(candidates)-1]
	for _, c := range candidates {
		if lipgloss.Width(c) <= avail {
			left = c
			break
		}
	}
	return headerStyle.Width(width).Render(left)
}

func (m Model) renderTabBar(width int) string {
	var tabs []string
	usedW := 2 // tabBarStyle horizontal padding

	// Virtual "0 All" tab at the left.
	var allTab string
	if m.isAllTab() {
		allTab = activeTabStyle.Render("0 All")
	} else {
		allTab = inactiveTabStyle.Render("0 All")
	}
	tabs = append(tabs, allTab)
	usedW += lipgloss.Width(allTab) + 1

	for i, r := range m.repos {
		num := ""
		if i < 9 {
			num = fmt.Sprintf("%d ", i+1)
		}
		remoteSuffix := ""
		if r.Pulling {
			remoteSuffix = " ⟳"
		} else if r.Remote.Behind > 0 {
			remoteSuffix = fmt.Sprintf(" ↓%d", r.Remote.Behind)
		}

		var rendered string
		switch {
		case i == m.activeIdx:
			rendered = activeTabStyle.Render(fmt.Sprintf("%s%s%s", num, r.Name, remoteSuffix))
		case r.UnreadCount > 0 && r.UnreadHighRisk:
			rendered = highRiskTabStyle.Render(fmt.Sprintf("%s%s ⚠+%d%s", num, r.Name, r.UnreadCount, remoteSuffix))
		case r.UnreadCount > 0:
			rendered = unreadTabStyle.Render(fmt.Sprintf("%s%s ●+%d%s", num, r.Name, r.UnreadCount, remoteSuffix))
		case r.Remote.Behind > 0:
			rendered = remoteBehindTabStyle.Render(fmt.Sprintf("%s%s%s", num, r.Name, remoteSuffix))
		default:
			rendered = inactiveTabStyle.Render(fmt.Sprintf("%s%s", num, r.Name))
		}
		tabW := lipgloss.Width(rendered) + 1
		if usedW+tabW > width-4 && len(tabs) > 1 && i > m.activeIdx {
			tabs = append(tabs, badgeDimStyle.Render(fmt.Sprintf("+%d", len(m.repos)-i)))
			break
		}
		tabs = append(tabs, rendered)
		usedW += tabW
	}
	return tabBarStyle.Width(width).Render(strings.Join(tabs, " "))
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%dm前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh前", int(d.Hours()))
	default:
		return t.Format("01-02")
	}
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

func (m Model) renderList(visible []listItem, width, maxRows int) string {
	if len(m.allItems()) == 0 {
		return normalRowStyle.Render("\n  （当前仓库暂无 commit，提交或拉取新 commit 后将自动刷新）\n")
	}
	if len(visible) == 0 {
		return normalRowStyle.Render(fmt.Sprintf("\n  （没有匹配 %q 的 commit，按 Esc 清除过滤）\n", m.filterQuery))
	}

	start := 0
	if m.cursor >= maxRows {
		start = m.cursor - maxRows + 1
	}
	end := min(len(visible), start+maxRows)

	isAll := m.isAllTab()
	repoColW := 0
	if isAll {
		repoColW = 11 // "[repoName] "
	}

	// Column widths: icon(2) + time(11) + repoColW + hash(7) + author(10) + type(8) + gaps(10) = 48 + repoColW
	summaryWidth := width - 50 - repoColW
	if summaryWidth < 14 {
		summaryWidth = 14
	}

	var rows []string
	for i := start; i < end; i++ {
		item := visible[i]
		r := m.repoAt(item.repoIdx)
		c := item.commit
		isSelected := i == m.cursor

		icon := okIconStyle.Render("✓")
		changeType := ""
		riskLevel := ""
		summary := ""
		if rec, ok := r.Records[c.Hash]; ok && rec.Brief != "" {
			changeType = rec.ChangeType
			riskLevel = rec.RiskLevel
			summary = rec.Brief
		} else if r.Pending[c.Hash] {
			icon = m.spinner.View()
			summary = "AI 总结中… (" + c.Subject + ")"
		} else if errMsg, ok := r.Errors[c.Hash]; ok {
			icon = errIconStyle.Render("✗")
			summary = "失败: " + errMsg
		} else {
			icon = badgeDimStyle.Render("○")
			summary = c.Subject
		}

		timeCol := padOrTruncate(c.Date.Format("01-02 15:04"), 11)
		hashCol := padOrTruncate(c.ShortHash, 7)
		authorCol := padOrTruncate(c.Author, 10)

		repoPlain := ""
		repoStyled := ""
		if isAll {
			tag := padOrTruncate("["+r.Name+"]", 10)
			repoPlain = tag + " "
			repoStyled = sectionTitleStyle.Render(tag) + " "
		}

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
			plain := fmt.Sprintf(" %s %s  %s%s  %s  %s  %s%s", "▶", timeCol, repoPlain, hashCol, authorCol, typeColPlain, riskPrefixPlain, sumCol)
			rows = append(rows, selectedRowStyle.Width(width).Render(plain))
		} else {
			line := fmt.Sprintf(" %s %s  %s%s  %s  %s  %s%s",
				icon,
				timeStyle.Render(timeCol),
				repoStyled,
				hashStyle.Render(hashCol),
				authorStyle.Render(authorCol),
				renderTypeBadge(changeType),
				riskPrefixStyled,
				normalRowStyle.Render(sumCol),
			)
			rows = append(rows, line)
		}
	}

	for len(rows) < maxRows {
		rows = append(rows, "")
	}

	return strings.Join(rows, "\n")
}

func (m Model) renderDetail(visible []listItem, width, maxHeight int) string {
	innerWidth := width - 4
	if innerWidth < 40 {
		innerWidth = 40
	}

	if len(visible) == 0 || m.cursor < 0 || m.cursor >= len(visible) {
		return detailBoxStyle.Width(width - 2).Render("暂无选中提交")
	}

	item := visible[m.cursor]
	r := m.repoAt(item.repoIdx)
	c := item.commit
	var lines []string

	repoPrefix := ""
	if m.isAllTab() && r != nil {
		repoPrefix = "[" + r.Name + "] "
	}

	lines = append(lines, fmt.Sprintf("%s %s  %s",
		sectionTitleStyle.Render(repoPrefix+c.ShortHash),
		padOrTruncate(c.Subject, innerWidth-24-len(repoPrefix)),
		badgeDimStyle.Render(c.Date.Format("2006-01-02 15:04")),
	))

	if rec, ok := r.Records[c.Hash]; ok {
		badgeLine := sectionTitleStyle.Render("AI 总结: ")
		if rec.ChangeType != "" {
			badgeLine += "[" + renderTypeBadge(rec.ChangeType) + "] "
		}
		if rb := renderRiskBadge(rec.RiskLevel); rb != "" {
			badgeLine += rb + " "
			if rec.RiskReason != "" {
				badgeLine += badgeDimStyle.Render("(" + rec.RiskReason + ") ")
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
	} else if r.Pending[c.Hash] {
		lines = append(lines, pendingIconStyle.Render("正在调用 AI 生成此 commit 的简要总结…"))
	} else if errMsg, ok := r.Errors[c.Hash]; ok {
		lines = append(lines, errIconStyle.Render("AI 总结失败: "+errMsg+"（按 r 重试）"))
	} else {
		lines = append(lines, badgeDimStyle.Render("尚未生成 AI 总结（按 r 触发生成，按 Enter 查看完整 Diff）"))
	}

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
