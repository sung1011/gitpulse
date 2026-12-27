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
			{"w", "切换 Diff 长行自动换行（开 / 关）"},
			{"y", "复制当前 commit 的 AI 摘要到剪贴板"},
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

func (m Model) renderFullscreenDetail(width int) string {
	c := m.detailCommit
	r := m.repoAt(m.detailRepoIdx)
	repoName := ""
	if r != nil {
		repoName = r.Name + " · "
	}
	wrapTag := "换行:关"
	if m.detailWrap {
		wrapTag = "换行:开"
	}
	scrollPct := int(m.detailViewport.ScrollPercent() * 100)
	headerText := fmt.Sprintf(" Commit 详情 · %s%s  |  %s  |  %s  |  %s  |  %d%%",
		repoName,
		c.ShortHash,
		c.Author,
		c.Date.Format("2006-01-02 15:04:05"),
		wrapTag,
		scrollPct,
	)

	footer := "↑/↓ j/k 滚动 • u/d 翻页 • g/G 顶/底 • w 换行 • y 复制 • r 重总结 • ? 帮助 • Esc/Enter 返回"
	return strings.Join([]string{
		headerStyle.Width(width).Render(headerText),
		m.detailViewport.View(),
		m.renderStatusLine(),
		footerStyle.Render(footer),
	}, "\n")
}

func (m Model) buildFullDetailContent() string {
	c := m.detailCommit
	r := m.repoAt(m.detailRepoIdx)
	var b strings.Builder

	fmt.Fprintf(&b, "%s %s\n", sectionTitleStyle.Render("Commit:"), c.Hash)
	fmt.Fprintf(&b, "%s %s <%s>\n", sectionTitleStyle.Render("Author:"), c.Author, c.Date.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "\n%s\n%s\n", sectionTitleStyle.Render("原始提交信息:"), c.RawMessage())

	b.WriteString("\n" + sectionTitleStyle.Render("AI 总结:") + "\n")
	if r != nil {
		if rec, ok := r.Records[c.Hash]; ok {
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
		} else if r.Pending[c.Hash] {
			b.WriteString("  " + pendingIconStyle.Render("正在调用 AI 生成总结…") + "\n")
		} else if errMsg, ok := r.Errors[c.Hash]; ok {
			b.WriteString("  " + errIconStyle.Render("失败: "+errMsg+"（按 r 重试）") + "\n")
		} else {
			b.WriteString("  " + badgeDimStyle.Render("暂无摘要（按 r 生成）") + "\n")
		}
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
		wrapW := 0
		if m.detailWrap {
			wrapW = max(20, m.detailViewport.Width-2)
		}
		b.WriteString(colorizeDiff(m.detailDiff.Diff, wrapW) + "\n")
		if m.detailDiff.Truncated {
			b.WriteString("\n" + badgeDimStyle.Render(fmt.Sprintf("（Diff 过长，已截断显示前 %d 字符 / 共 %d 字符）",
				len([]rune(m.detailDiff.Diff)), m.detailDiff.OriginalLen)) + "\n")
		}
	} else {
		b.WriteString("\n" + badgeDimStyle.Render("（无文本 Diff 内容）") + "\n")
	}

	return b.String()
}

func colorizeDiff(diff string, wrapWidth int) string {
	lines := strings.Split(diff, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		var style *lipgloss.Style
		switch {
		case strings.HasPrefix(line, "diff --git"),
			strings.HasPrefix(line, "index "),
			strings.HasPrefix(line, "--- "),
			strings.HasPrefix(line, "+++ "):
			style = &diffHeaderStyle
		case strings.HasPrefix(line, "@@"):
			style = &diffHunkStyle
		case strings.HasPrefix(line, "+"):
			style = &diffAddStyle
		case strings.HasPrefix(line, "-"):
			style = &diffDelStyle
		}

		segments := []string{line}
		if wrapWidth > 0 {
			segments = strings.Split(wrapText(line, wrapWidth), "\n")
		}
		for _, seg := range segments {
			if style != nil {
				out = append(out, style.Render(seg))
			} else {
				out = append(out, seg)
			}
		}
	}
	return strings.Join(out, "\n")
}
